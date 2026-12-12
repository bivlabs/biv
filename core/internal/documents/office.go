package documents

import (
	"archive/zip"
	"bytes"
	"cmp"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const maxPartBytes = 64 << 20

const maxColumns = 1024

var (
	sectionPart   = regexp.MustCompile(`^Contents/section(\d+)\.xml$`)
	formatLiteral = regexp.MustCompile(`"[^"]*"|\[[^\]]*\]|\\.`)
)

type archive map[string]*zip.File

type relationship struct{ target, kind string }

type linked struct{ part, name string }

var slideFlow = flow{text: names("t"), skip: names("fld", "Fallback"), paragraph: names("p"),
	cell: names("tc"), row: names("tr"), empty: map[string]func(xml.StartElement) string{"br": constant("\n")},
	heading: func(element xml.StartElement) int {
		if kind := attribute(element, "type"); element.Name.Local == "ph" && (kind == "title" || kind == "ctrTitle") {
			return 2
		}
		return 0
	}}

var hwpxFlow = flow{text: names("t"), paragraph: names("p"), cell: names("tc"), row: names("tr"),
	empty: map[string]func(xml.StartElement) string{"tab": constant("\t"), "lineBreak": constant("\n"),
		"nbSpace": constant(" "), "fwSpace": constant(" "), "hyphen": constant("-")}}

var bookFlow = flow{skip: names("head", "script", "style"), keep: names("pre"), html: true,
	paragraph: names("p", "div", "h1", "h2", "h3", "h4", "h5", "h6", "li", "blockquote", "pre", "dt", "dd", "figcaption"),
	cell:      names("td", "th"), row: names("tr"), item: names("li"),
	empty: map[string]func(xml.StartElement) string{"br": constant("\n")},
	heading: func(element xml.StartElement) int {
		if name := element.Name.Local; len(name) == 2 && name[0] == 'h' && name[1] >= '1' && name[1] <= '6' {
			return int(name[1] - '0')
		}
		return 0
	}}

func wordFlow(styles map[string]string) flow {
	return flow{text: names("t"), skip: names("Fallback"), paragraph: names("p"),
		cell: names("tc"), row: names("tr"), item: names("numPr"),
		empty: map[string]func(xml.StartElement) string{"tab": constant("\t"), "br": constant("\n"), "cr": constant("\n")},
		heading: func(element xml.StartElement) int {
			if element.Name.Local != "pStyle" {
				return 0
			}
			id := attribute(element, "val")
			name := cmp.Or(styles[id], strings.ToLower(id))
			if name == "title" {
				return 1
			}
			level, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(name, "heading")))
			return level
		}}
}

func odfFlow(unit string) flow {
	return flow{skip: names("automatic-styles", "annotation", "tracked-changes", "note"),
		paragraph: names("p", "h"), cell: names("table-cell", "covered-table-cell"), row: names("table-row"), item: names("list-item"),
		empty: map[string]func(xml.StartElement) string{"tab": constant("\t"), "line-break": constant("\n"), "s": spaces},
		heading: func(element xml.StartElement) int {
			if element.Name.Local != "h" {
				return 0
			}
			level, _ := strconv.Atoi(attribute(element, "outline-level"))
			return max(level, 1)
		},
		unit: unit, unitTitle: "name"}
}

func isZip(data []byte) bool { return bytes.HasPrefix(data, []byte("PK\x03\x04")) }

func readZip(data []byte, request Request) (Result, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return Result{}, fmt.Errorf("%w: a damaged zip archive (%v)", ErrDocument, err)
	}
	files := archive{}
	for _, file := range reader.File {
		files[file.Name] = file
	}
	mimetype := ""
	if files["mimetype"] != nil {
		raw, err := files.part("mimetype")
		if err != nil {
			return Result{}, err
		}
		mimetype = strings.TrimSpace(string(raw))
	}
	document := func(kind, header string, f flow, parts ...string) (Result, error) {
		text, err := files.text(f, parts...)
		if err != nil {
			return Result{}, err
		}
		return whole(kind, header, text, request)
	}
	switch {
	case files["word/document.xml"] != nil:
		return document("docx", "Word document", wordFlow(files.wordStyles()), "word/document.xml")
	case files["xl/workbook.xml"] != nil:
		return files.workbook(request)
	case files["ppt/presentation.xml"] != nil:
		return files.presentation(request)
	case mimetype == "application/vnd.oasis.opendocument.text":
		return document("odt", "OpenDocument text", odfFlow(""), "content.xml")
	case mimetype == "application/vnd.oasis.opendocument.spreadsheet":
		return files.units("ods", "OpenDocument spreadsheet", "sheet", odfFlow("table"), request)
	case mimetype == "application/vnd.oasis.opendocument.presentation":
		return files.units("odp", "OpenDocument presentation", "slide", odfFlow("page"), request)
	case mimetype == "application/epub+zip":
		return files.book(request)
	case mimetype == "application/hwp+zip" || files["Contents/section0.xml"] != nil:
		return document("hwpx", "HWPX document", hwpxFlow, files.hwpxSections()...)
	}
	return Result{}, fmt.Errorf("%w: a zip archive of %s", ErrUnsupported, count(len(reader.File), "file"))
}

func (a archive) part(name string) ([]byte, error) {
	file := a[name]
	if file == nil {
		return nil, fmt.Errorf("%w: it has no %s", ErrDocument, name)
	}
	reader, err := file.Open()
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrDocument, name, err)
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, maxPartBytes+1))
	switch {
	case err != nil:
		return nil, fmt.Errorf("%w: %s: %v", ErrDocument, name, err)
	case len(data) > maxPartBytes:
		return nil, fmt.Errorf("%w: %s is over %d MiB unpacked", ErrDocument, name, maxPartBytes>>20)
	}
	return data, nil
}

func (a archive) text(f flow, parts ...string) (string, error) {
	texts := make([]string, 0, len(parts))
	for _, name := range parts {
		data, err := a.part(name)
		if err != nil {
			return "", err
		}
		text, err := f.read(data)
		if err != nil {
			return "", err
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, "\n\n"), nil
}

func (a archive) units(kind, header, unit string, f flow, request Request) (Result, error) {
	data, err := a.part("content.xml")
	if err != nil {
		return Result{}, err
	}
	sections, err := f.sections(data)
	if err != nil {
		return Result{}, err
	}
	return paged(kind, header, unit, len(sections), request, func(i int) (section, error) { return sections[i], nil })
}

func (a archive) hwpxSections() []string {
	var parts []string
	for name := range a {
		if sectionPart.MatchString(name) {
			parts = append(parts, name)
		}
	}
	slices.SortFunc(parts, func(x, y string) int {
		i, _ := strconv.Atoi(sectionPart.FindStringSubmatch(x)[1])
		j, _ := strconv.Atoi(sectionPart.FindStringSubmatch(y)[1])
		return cmp.Compare(i, j)
	})
	return parts
}

func (a archive) wordStyles() map[string]string {
	styles := map[string]string{}
	data, err := a.part("word/styles.xml")
	if err != nil {
		return styles
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	id := ""
	for {
		token, err := decoder.Token()
		if err != nil {
			return styles
		}
		if start, ok := token.(xml.StartElement); ok {
			switch start.Name.Local {
			case "style":
				id = attribute(start, "styleId")
			case "name":
				if id != "" {
					styles[id] = strings.ToLower(attribute(start, "val"))
				}
			}
		}
	}
}

func (a archive) relationships(part string) map[string]relationship {
	dir, file := path.Split(part)
	targets := map[string]relationship{}
	data, err := a.part(dir + "_rels/" + file + ".rels")
	if err != nil {
		return targets
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if err != nil {
			return targets
		}
		if element, ok := token.(xml.StartElement); ok && element.Name.Local == "Relationship" {
			target := attribute(element, "Target")
			if strings.HasPrefix(target, "/") {
				target = strings.TrimPrefix(target, "/")
			} else {
				target = path.Join(dir, target)
			}
			targets[attribute(element, "Id")] = relationship{target: target, kind: attribute(element, "Type")}
		}
	}
}

func relationID(element xml.StartElement) string {
	for _, attr := range element.Attr {
		if attr.Name.Local == "id" && strings.HasSuffix(attr.Name.Space, "/relationships") {
			return attr.Value
		}
	}
	return ""
}

func (a archive) ordered(main, element string) ([]linked, error) {
	data, err := a.part(main)
	if err != nil {
		return nil, err
	}
	rels := a.relationships(main)
	var parts []linked
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return parts, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrDocument, err)
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == element {
			if rel, ok := rels[relationID(start)]; ok {
				parts = append(parts, linked{rel.target, attribute(start, "name")})
			}
		}
	}
}

func (a archive) presentation(request Request) (Result, error) {
	slides, err := a.ordered("ppt/presentation.xml", "sldId")
	if err != nil {
		return Result{}, err
	}
	return paged("pptx", "PowerPoint presentation", "slide", len(slides), request, func(i int) (section, error) {
		data, err := a.part(slides[i].part)
		if err != nil {
			return section{}, err
		}
		text, err := slideFlow.read(data)
		if err != nil {
			return section{}, err
		}
		for _, rel := range a.relationships(slides[i].part) {
			if !strings.HasSuffix(rel.kind, "/notesSlide") || a[rel.target] == nil {
				continue
			}
			data, err := a.part(rel.target)
			if err != nil {
				return section{}, err
			}
			notes, err := slideFlow.read(data)
			if err != nil {
				return section{}, err
			}
			if notes != "" {
				text += "\nNotes: " + notes
			}
		}
		return section{text: text}, nil
	})
}

func (a archive) workbook(request Request) (Result, error) {
	sheets, err := a.ordered("xl/workbook.xml", "sheet")
	if err != nil {
		return Result{}, err
	}
	shared, err := a.sharedStrings()
	if err != nil {
		return Result{}, err
	}
	dates := a.dateStyles()
	return paged("xlsx", "Excel workbook", "sheet", len(sheets), request, func(i int) (section, error) {
		text, err := a.sheetRows(sheets[i].part, shared, dates)
		return section{title: sheets[i].name, text: text}, err
	})
}

func (a archive) sharedStrings() ([]string, error) {
	if a["xl/sharedStrings.xml"] == nil {
		return nil, nil
	}
	data, err := a.part("xl/sharedStrings.xml")
	if err != nil {
		return nil, err
	}
	var shared []string
	var item strings.Builder
	inText, skip := false, 0
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return shared, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrDocument, err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch {
			case skip > 0 || t.Name.Local == "rPh":
				skip++
			case t.Name.Local == "si":
				item.Reset()
			case t.Name.Local == "t":
				inText = true
			}
		case xml.EndElement:
			switch {
			case skip > 0:
				skip--
			case t.Name.Local == "t":
				inText = false
			case t.Name.Local == "si":
				shared = append(shared, item.String())
			}
		case xml.CharData:
			if inText && skip == 0 {
				item.Write(t)
			}
		}
	}
}

func (a archive) dateStyles() []bool {
	data, err := a.part("xl/styles.xml")
	if err != nil {
		return nil
	}
	codes := map[string]string{}
	var dates []bool
	inCellStyles := false
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if err != nil {
			return dates
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "numFmt":
				codes[attribute(t, "numFmtId")] = attribute(t, "formatCode")
			case "cellXfs":
				inCellStyles = true
			case "xf":
				if inCellStyles {
					id := attribute(t, "numFmtId")
					dates = append(dates, isDateFormat(id, codes[id]))
				}
			}
		case xml.EndElement:
			if t.Name.Local == "cellXfs" {
				inCellStyles = false
			}
		}
	}
}

func isDateFormat(id, code string) bool {
	if n, err := strconv.Atoi(id); err == nil && (n >= 14 && n <= 22 || n >= 27 && n <= 36 || n >= 45 && n <= 47 || n >= 50 && n <= 58) {
		return true
	}
	return strings.ContainsAny(strings.ToLower(formatLiteral.ReplaceAllString(code, "")), "ymdhs")
}

func serialDate(value string) (string, bool) {
	serial, err := strconv.ParseFloat(value, 64)
	if err != nil || serial < 0 || serial >= 2958466 {
		return "", false
	}
	days := math.Floor(serial)
	seconds := math.Round((serial - days) * 86400)
	when := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(days)).Add(time.Duration(seconds) * time.Second)
	switch {
	case days == 0:
		return when.Format("15:04:05"), true
	case seconds == 0:
		return when.Format("2006-01-02"), true
	}
	return when.Format("2006-01-02 15:04:05"), true
}

func (a archive) sheetRows(part string, shared []string, dates []bool) (string, error) {
	data, err := a.part(part)
	if err != nil {
		return "", err
	}
	var out, value strings.Builder
	var row []string
	column, kind, style, inValue := 0, "", 0, false
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for out.Len() <= MaxTextBytes {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrDocument, err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				row = row[:0]
			case "c":
				column, kind = cellColumn(attribute(t, "r"), len(row)), attribute(t, "t")
				style, _ = strconv.Atoi(attribute(t, "s"))
				value.Reset()
			case "v", "t":
				inValue = true
			}
		case xml.CharData:
			if inValue {
				value.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v", "t":
				inValue = false
			case "c":
				if column < maxColumns {
					for len(row) < column {
						row = append(row, "")
					}
					row = append(row[:column], cellText(value.String(), kind, style, shared, dates))
				}
			case "row":
				for len(row) > 0 && row[len(row)-1] == "" {
					row = row[:len(row)-1]
				}
				if len(row) > 0 {
					out.WriteString("| " + strings.Join(row, " | ") + " |\n")
				}
			}
		}
	}
	return strings.TrimSpace(out.String()), nil
}

func cellText(value, kind string, style int, shared []string, dates []bool) string {
	switch kind {
	case "s":
		if index, err := strconv.Atoi(value); err == nil && index >= 0 && index < len(shared) {
			value = shared[index]
		}
	case "b":
		value = map[string]string{"0": "FALSE", "1": "TRUE"}[value]
	case "", "n":
		if style >= 0 && style < len(dates) && dates[style] {
			if date, ok := serialDate(value); ok {
				value = date
			}
		}
	}
	return strings.ReplaceAll(strings.Join(strings.Fields(value), " "), "|", `\|`)
}

func cellColumn(reference string, next int) int {
	column := 0
	for _, letter := range reference {
		if letter < 'A' || letter > 'Z' {
			break
		}
		column = column*26 + int(letter-'A') + 1
		if column > maxColumns {
			return maxColumns
		}
	}
	if column == 0 {
		return next
	}
	return column - 1
}

func (a archive) book(request Request) (Result, error) {
	container, err := a.part("META-INF/container.xml")
	if err != nil {
		return Result{}, err
	}
	root := ""
	decoder := xml.NewDecoder(bytes.NewReader(container))
	for root == "" {
		token, err := decoder.Token()
		if err != nil {
			return Result{}, fmt.Errorf("%w: its container names no package", ErrDocument)
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == "rootfile" {
			root = attribute(start, "full-path")
		}
	}
	opf, err := a.part(root)
	if err != nil {
		return Result{}, err
	}
	manifest := map[string]string{}
	var chapters []string
	decoder = xml.NewDecoder(bytes.NewReader(opf))
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Result{}, fmt.Errorf("%w: %v", ErrDocument, err)
		}
		start, ok := token.(xml.StartElement)
		switch {
		case !ok:
		case start.Name.Local == "item" && strings.Contains(attribute(start, "media-type"), "html"):
			if href, err := url.PathUnescape(attribute(start, "href")); err == nil {
				manifest[attribute(start, "id")] = path.Join(path.Dir(root), href)
			}
		case start.Name.Local == "itemref":
			if chapter, ok := manifest[attribute(start, "idref")]; ok {
				chapters = append(chapters, chapter)
			}
		}
	}
	return paged("epub", "EPUB book", "chapter", len(chapters), request, func(i int) (section, error) {
		data, err := a.part(chapters[i])
		if err != nil {
			return section{}, err
		}
		text, err := bookFlow.read(data)
		return section{text: text}, err
	})
}
