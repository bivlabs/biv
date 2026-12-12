package documents

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type flow struct {
	text      map[string]bool
	skip      map[string]bool
	keep      map[string]bool
	paragraph map[string]bool
	cell, row map[string]bool
	item      map[string]bool
	empty     map[string]func(xml.StartElement) string
	heading   func(xml.StartElement) int
	unit      string
	unitTitle string
	html      bool
}

func names(list ...string) map[string]bool {
	set := make(map[string]bool, len(list))
	for _, name := range list {
		set[name] = true
	}
	return set
}

func constant(text string) func(xml.StartElement) string {
	return func(xml.StartElement) string { return text }
}

func attribute(element xml.StartElement, name string) string {
	for _, attr := range element.Attr {
		if attr.Name.Local == name {
			return attr.Value
		}
	}
	return ""
}

func (f flow) sections(data []byte) ([]section, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	if f.html {
		decoder.Strict, decoder.AutoClose, decoder.Entity = false, xml.HTMLAutoClose, xml.HTMLEntity
	}
	var (
		sections               []section
		out, line              strings.Builder
		cells                  []string
		skip, text, keep, cell int
		level                  int
		item                   bool
		title                  string
	)
	flush := func() {
		if words := strings.TrimSpace(line.String()); words != "" {
			switch {
			case level > 0:
				out.WriteString(strings.Repeat("#", min(level, 6)) + " ")
			case item:
				out.WriteString("- ")
			}
			out.WriteString(words + "\n")
		}
		line.Reset()
		level, item = 0, false
	}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrDocument, err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if skip > 0 || f.skip[name] {
				skip++
				continue
			}
			switch {
			case name == f.unit:
				flush()
				out.Reset()
				title = attribute(t, f.unitTitle)
			case f.row[name]:
				flush()
				cells = nil
			case f.cell[name]:
				cell++
			}
			if f.text[name] {
				text++
			}
			if f.keep[name] {
				keep++
			}
			if f.item[name] {
				item = true
			}
			if f.heading != nil {
				if h := f.heading(t); h > 0 {
					level = h
				}
			}
			if write := f.empty[name]; write != nil {
				line.WriteString(write(t))
			}
		case xml.EndElement:
			name := t.Name.Local
			if skip > 0 {
				skip--
				continue
			}
			if f.text[name] {
				text--
			}
			if f.keep[name] {
				keep--
			}
			switch {
			case name == f.unit:
				flush()
				sections = append(sections, section{title: title, text: strings.TrimSpace(out.String())})
				out.Reset()
			case f.cell[name]:
				cell--
				cells = append(cells, strings.ReplaceAll(strings.Join(strings.Fields(line.String()), " "), "|", `\|`))
				line.Reset()
				level, item = 0, false
			case f.row[name]:
				for len(cells) > 0 && cells[len(cells)-1] == "" {
					cells = cells[:len(cells)-1]
				}
				if len(cells) > 0 {
					out.WriteString("| " + strings.Join(cells, " | ") + " |\n")
				}
				cells = nil
			case f.paragraph[name]:
				if cell > 0 {
					space(&line)
				} else {
					flush()
				}
			}
		case xml.CharData:
			switch {
			case skip > 0 || f.text != nil && text == 0:
			case keep > 0:
				line.Write(t)
			default:
				words(&line, string(t))
			}
		}
	}
	if f.unit == "" {
		flush()
		sections = append(sections, section{text: strings.TrimSpace(out.String())})
	}
	return sections, nil
}

func (f flow) read(data []byte) (string, error) {
	sections, err := f.sections(data)
	if err != nil {
		return "", err
	}
	return sections[0].text, nil
}

func words(line *strings.Builder, text string) {
	if text == "" {
		return
	}
	if isSpace(rune(text[0])) {
		space(line)
	}
	fields := strings.FieldsFunc(text, isSpace)
	line.WriteString(strings.Join(fields, " "))
	if len(fields) > 0 && isSpace(rune(text[len(text)-1])) {
		space(line)
	}
}

func space(line *strings.Builder) {
	if s := line.String(); s != "" && !isSpace(rune(s[len(s)-1])) {
		line.WriteByte(' ')
	}
}

func isSpace(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' }

func spaces(element xml.StartElement) string {
	count, err := strconv.Atoi(attribute(element, "c"))
	if err != nil || count < 1 {
		count = 1
	}
	return strings.Repeat(" ", min(count, 64))
}
