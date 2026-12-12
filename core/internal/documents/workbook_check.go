package documents

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
)

var errFormula = errors.New("worksheet or formula cannot be independently evaluated")

type numberCell struct {
	Ref     string `xml:"r,attr"`
	Type    string `xml:"t,attr"`
	Formula *struct {
		Type string `xml:"t,attr"`
		Text string `xml:",chardata"`
	} `xml:"f"`
	Value string `xml:"v"`
}

var cellRef = regexp.MustCompile(`^([A-Z]{1,3})([1-9][0-9]{0,6})$`)
var formulaChars = regexp.MustCompile(`^[A-Za-z0-9$.,:+*/() -]+$`)
var sumRange = regexp.MustCompile(`\bSUM\( *([A-Z]{1,3}[1-9][0-9]*) *: *([A-Z]{1,3}[1-9][0-9]*) *\)`)
var decimal = regexp.MustCompile(`^(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[Ee][+-]?[0-9]+)?$`)
var absoluteRef = regexp.MustCompile(`\$?([A-Z]{1,3})\$?([1-9][0-9]*)`)

func WorkbookMatches(data []byte, sheet, address string, expected float64) (bool, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) > 4096 {
		return false, errFormula
	}
	files := archive{}
	for _, f := range z.File {
		if files[f.Name] != nil {
			return false, errFormula
		}
		files[f.Name] = f
	}
	main := ""
	for _, rel := range files.relationships("") {
		if strings.HasSuffix(rel.kind, "/officeDocument") {
			if main != "" {
				return false, errFormula
			}
			main = rel.target
		}
	}
	if main != "xl/workbook.xml" || files["[Content_Types].xml"] == nil {
		return false, errFormula
	}
	sheets, err := files.ordered("xl/workbook.xml", "sheet")
	if err != nil {
		return false, err
	}
	var part string
	for _, s := range sheets {
		if s.name == sheet {
			if part != "" {
				return false, errFormula
			}
			part = s.part
		}
	}
	if f := files[part]; f == nil || f.UncompressedSize64 > 8<<20 {
		return false, errFormula
	}
	b, err := files.part(part)
	if err != nil {
		return false, err
	}
	dec := xml.NewDecoder(bytes.NewReader(b))
	w := calculator{cells: map[string]numberCell{}, active: map[string]bool{}, memo: map[string]float64{}, budget: 100000}
	var stack []string
	for {
		t, e := dec.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			return false, e
		}
		switch el := t.(type) {
		case xml.StartElement:
			if len(stack) == 3 && stack[0] == "worksheet" && stack[1] == "sheetData" && stack[2] == "row" && el.Name.Local == "c" {
				var c numberCell
				if e = dec.DecodeElement(&c, &el); e != nil {
					return false, e
				}
				if _, ok := w.cells[c.Ref]; ok || len(w.cells) >= 100000 {
					return false, errFormula
				}
				w.cells[c.Ref] = c
			} else {
				stack = append(stack, el.Name.Local)
			}
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		}
	}
	c := w.cells[address]
	if c.Formula == nil {
		return false, errFormula
	}
	value, err := w.number(address)
	if err != nil {
		return false, err
	}
	if c.Value != "" {
		stored, e := strconv.ParseFloat(c.Value, 64)
		if e != nil || !sameNumber(stored, value) {
			return false, nil
		}
	}
	return sameNumber(value, expected), nil
}

func sameNumber(a, b float64) bool {
	if math.IsInf(a, 0) || math.IsInf(b, 0) || math.IsNaN(a) || math.IsNaN(b) {
		return false
	}
	m := math.Max(math.Abs(a), math.Abs(b))
	return a == b || math.Abs(a-b) <= 4*(m-math.Nextafter(m, 0))
}

type calculator struct {
	cells  map[string]numberCell
	active map[string]bool
	memo   map[string]float64
	budget int
}

func (w *calculator) number(ref string) (float64, error) {
	w.budget--
	if w.budget < 0 || w.active[ref] || len(w.active) > 64 || !cellRef.MatchString(ref) {
		return 0, errFormula
	}
	if n, ok := w.memo[ref]; ok {
		return n, nil
	}
	c, ok := w.cells[ref]
	if !ok || c.Type != "" && c.Type != "n" {
		return 0, errFormula
	}
	if c.Formula == nil {
		return strconv.ParseFloat(c.Value, 64)
	}
	s := strings.ToUpper(strings.TrimSpace(c.Formula.Text))
	if c.Formula.Type != "" && c.Formula.Type != "normal" || len(s) > 1024 || !formulaChars.MatchString(s) {
		return 0, errFormula
	}
	if strings.Contains(s, "//") || strings.Contains(s, "/*") {
		return 0, errFormula
	}
	s = sumRange.ReplaceAllString(absoluteRef.ReplaceAllString(s, "$1$2"), "SUM_RANGE($1,$2)")
	expr, err := parser.ParseExpr(s)
	if err != nil {
		return 0, errFormula
	}
	w.active[ref] = true
	n, err := w.eval(expr)
	delete(w.active, ref)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, errFormula
	}
	w.memo[ref] = n
	return n, nil
}

func (w *calculator) eval(expr ast.Expr) (float64, error) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if decimal.MatchString(e.Value) {
			return strconv.ParseFloat(e.Value, 64)
		}
	case *ast.Ident:
		return w.number(e.Name)
	case *ast.ParenExpr:
		return w.eval(e.X)
	case *ast.UnaryExpr:
		n, err := w.eval(e.X)
		if e.Op == token.SUB {
			return -n, err
		}
		if e.Op == token.ADD {
			return n, err
		}
	case *ast.BinaryExpr:
		a, err := w.eval(e.X)
		if err != nil {
			return 0, err
		}
		b, err := w.eval(e.Y)
		if err != nil {
			return 0, err
		}
		switch e.Op {
		case token.ADD:
			return a + b, nil
		case token.SUB:
			return a - b, nil
		case token.MUL:
			return a * b, nil
		case token.QUO:
			if b != 0 {
				return a / b, nil
			}
		}
	case *ast.CallExpr:
		fn, ok := e.Fun.(*ast.Ident)
		if !ok {
			return 0, errFormula
		}
		if fn.Name == "SUM_RANGE" && len(e.Args) == 2 {
			first, ok := e.Args[0].(*ast.Ident)
			last, end := e.Args[1].(*ast.Ident)
			if ok && end {
				return w.sum(first.Name, last.Name)
			}
		}
		if fn.Name == "SUM" && len(e.Args) > 0 {
			var sum float64
			for _, arg := range e.Args {
				n, err := w.eval(arg)
				if err != nil {
					return 0, err
				}
				sum += n
			}
			return sum, nil
		}
	}
	return 0, errFormula
}

func coordinates(ref string) (int, int) {
	m := cellRef.FindStringSubmatch(ref)
	if m == nil {
		return 0, 0
	}
	col := 0
	for _, r := range m[1] {
		col = col*26 + int(r-'A'+1)
	}
	row, _ := strconv.Atoi(m[2])
	return col, row
}
func (w *calculator) sum(from, to string) (float64, error) {
	x, y := coordinates(from)
	right, bottom := coordinates(to)
	if x == 0 || y == 0 || right < x || bottom < y || int64(right-x+1)*int64(bottom-y+1) > int64(w.budget) {
		return 0, errFormula
	}
	var sum float64
	for i := x; i <= right; i++ {
		col := ""
		for k := i; k > 0; k = (k - 1) / 26 {
			col = string(rune('A'+(k-1)%26)) + col
		}
		for j := y; j <= bottom; j++ {
			name := col + strconv.Itoa(j)
			if _, ok := w.cells[name]; !ok {
				w.budget--
				continue
			}
			n, err := w.number(name)
			if err != nil {
				return 0, err
			}
			sum += n
		}
	}
	return sum, nil
}
