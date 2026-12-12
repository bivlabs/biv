package documents_test

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/documents"
)

const (
	wordNS  = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"`
	sheetNS = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
	relsNS  = `xmlns="http://schemas.openxmlformats.org/package/2006/relationships"`
	slideNS = `xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
	odfNS   = `xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0" xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0" xmlns:presentation="urn:oasis:names:tc:opendocument:xmlns:presentation:1.0" xmlns:number="urn:oasis:names:tc:opendocument:xmlns:datastyle:1.0"`
	hwpxNS  = `xmlns:hs="http://www.hancom.co.kr/hwpml/2011/section" xmlns:hp="http://www.hancom.co.kr/hwpml/2011/paragraph"`
	relType = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
)

func zipped(t *testing.T, files ...string) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := zip.NewWriter(&out)
	for i := 0; i+1 < len(files); i += 2 {
		w, err := writer.Create(files[i])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, files[i+1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func readOK(t *testing.T, data []byte, request documents.Request) documents.Result {
	t.Helper()
	result, err := documents.Read(t.Context(), data, request)
	if err != nil {
		t.Fatalf("read %+v: %v", request, err)
	}
	return result
}

func expect(t *testing.T, what string, result documents.Result, kind, want string) {
	t.Helper()
	if result.Kind != kind || result.Text != want {
		t.Fatalf("%s: kind %q\n%q\nwant kind %q\n%q", what, result.Kind, result.Text, kind, want)
	}
}

func TestReadWordDocumentKeepsHeadingsListsAndTables(t *testing.T) {
	doc := zipped(t,
		"word/styles.xml", `<w:styles `+wordNS+`><w:style w:styleId="a3"><w:name w:val="Title"/></w:style><w:style w:styleId="1"><w:name w:val="heading 1"/></w:style></w:styles>`,
		"word/document.xml", `<w:document `+wordNS+`><w:body>`+
			`<w:p><w:pPr><w:pStyle w:val="a3"/></w:pPr><w:r><w:t>Field Manual</w:t></w:r></w:p>`+
			`<w:p><w:pPr><w:pStyle w:val="1"/></w:pPr><w:r><w:t>Scope</w:t></w:r></w:p>`+
			`<w:p><w:r><w:t>Hello</w:t></w:r><w:r><w:t xml:space="preserve"> world</w:t></w:r><w:r><w:tab/><w:t>tabbed</w:t><w:br/><w:t>next line</w:t></w:r></w:p>`+
			`<w:p><w:pPr><w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>first item</w:t></w:r></w:p>`+
			`<w:p><w:r><mc:AlternateContent><mc:Choice Requires="wps"><w:txbxContent><w:p><w:r><w:t>boxed</w:t></w:r></w:p></w:txbxContent></mc:Choice>`+
			`<mc:Fallback><w:txbxContent><w:p><w:r><w:t>boxed</w:t></w:r></w:p></w:txbxContent></mc:Fallback></mc:AlternateContent></w:r></w:p>`+
			`<w:tbl><w:tr><w:tc><w:p><w:r><w:t>Name</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>a|b</w:t></w:r></w:p><w:p><w:r><w:t>more</w:t></w:r></w:p></w:tc></w:tr>`+
			`<w:tr><w:tc><w:p><w:r><w:t>홍길동</w:t></w:r></w:p></w:tc><w:tc><w:p/></w:tc></w:tr></w:tbl>`+
			`<w:p><w:r><w:delText>deleted</w:delText></w:r><w:r><w:instrText>PAGE</w:instrText></w:r><w:r><w:t>end</w:t></w:r></w:p>`+
			`</w:body></w:document>`)
	expect(t, "a Word document", readOK(t, doc, documents.Request{Name: "manual.docx"}), "docx",
		"Word document.\n\n# Field Manual\n# Scope\nHello world\ttabbed\nnext line\n- first item\nboxed\n| Name | a\\|b more |\n| 홍길동 |\nend\n")
	if _, err := documents.Read(t.Context(), doc, documents.Request{Images: true}); !errors.Is(err, documents.ErrRequest) {
		t.Fatalf("a Word document read with images: %v", err)
	}
}

func TestReadWorkbookReadsSheetsInOrderWithDatesAndSharedStrings(t *testing.T) {
	book := zipped(t,
		"xl/workbook.xml", `<workbook `+sheetNS+`><sheets><sheet name="Summary" sheetId="2" r:id="rId2"/><sheet name="Data" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels", `<Relationships `+relsNS+`><Relationship Id="rId1" Type="`+relType+`worksheet" Target="worksheets/sheet1.xml"/>`+
			`<Relationship Id="rId2" Type="`+relType+`worksheet" Target="/xl/worksheets/sheet2.xml"/></Relationships>`,
		"xl/sharedStrings.xml", `<sst `+sheetNS+`><si><t>Name</t></si><si><r><t>Ri</t></r><r><t>ch</t></r><rPh><t>ignored</t></rPh></si><si><t>a|b</t></si></sst>`,
		"xl/styles.xml", `<styleSheet `+sheetNS+`><numFmts><numFmt numFmtId="164" formatCode="yyyy\-mm\-dd hh:mm"/><numFmt numFmtId="165" formatCode="&quot;d&quot;0"/></numFmts>`+
			`<cellStyleXfs><xf numFmtId="14"/></cellStyleXfs><cellXfs><xf numFmtId="0"/><xf numFmtId="14"/><xf numFmtId="164"/><xf numFmtId="165"/></cellXfs></styleSheet>`,
		"xl/worksheets/sheet1.xml", `<worksheet `+sheetNS+`><sheetData>`+
			`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" t="s"><v>2</v></c></row>`+
			`<row r="2"><c r="A2" t="inlineStr"><is><t>inline</t></is></c><c r="B2"><v>3.5</v></c><c r="C2" t="b"><v>1</v></c><c r="D2" s="1"><v>45000</v></c>`+
			`<c r="E2" s="2"><v>45000.5</v></c><c r="F2" s="3"><v>7</v></c><c r="G2" s="2"><v>0.75</v></c></row>`+
			`<row r="3"/><row r="4"><c r="A4"><f>SUM(B2)</f><v>3.5</v></c></row></sheetData></worksheet>`,
		"xl/worksheets/sheet2.xml", `<worksheet `+sheetNS+`><sheetData><row r="1"><c r="A1" t="s"><v>1</v></c></row></sheetData></worksheet>`)
	data := "| Name |  | a\\|b |\n| inline | 3.5 | TRUE | 2023-03-15 | 2023-03-15 12:00:00 | 7 | 18:00:00 |\n| 3.5 |"
	expect(t, "a workbook", readOK(t, book, documents.Request{Name: "plan.xlsx"}), "xlsx",
		"Excel workbook, 2 sheets. Sheets 1-2 follow.\n\n--- sheet 1: Summary ---\n| Rich |\n\n--- sheet 2: Data ---\n"+data+"\n")
	expect(t, "sheet 2", readOK(t, book, documents.Request{Pages: "2"}), "xlsx",
		"Excel workbook, 2 sheets. Sheet 2 follows.\n\n--- sheet 2: Data ---\n"+data+"\n")
	if _, err := documents.Read(t.Context(), book, documents.Request{Pages: "3"}); !errors.Is(err, documents.ErrRequest) ||
		!strings.Contains(err.Error(), "the Excel workbook has 2 sheets") {
		t.Fatalf("sheet 3 of 2: %v", err)
	}
}

func TestReadPresentationFollowsSlideOrderAndAddsNotes(t *testing.T) {
	deck := zipped(t,
		"ppt/presentation.xml", `<p:presentation `+slideNS+`><p:sldIdLst><p:sldId id="256" r:id="rId3"/><p:sldId id="257" r:id="rId2"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels", `<Relationships `+relsNS+`><Relationship Id="rId2" Type="`+relType+`slide" Target="slides/slide1.xml"/>`+
			`<Relationship Id="rId3" Type="`+relType+`slide" Target="slides/slide2.xml"/></Relationships>`,
		"ppt/slides/slide2.xml", `<p:sld `+slideNS+`><p:cSld><p:spTree>`+
			`<p:sp><p:nvSpPr><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>Mission</a:t></a:r></a:p></p:txBody></p:sp>`+
			`<p:sp><p:txBody><a:p><a:r><a:t>Hold the</a:t></a:r><a:r><a:t xml:space="preserve"> bridge</a:t></a:r><a:br/><a:r><a:t>until 0600</a:t></a:r></a:p>`+
			`<a:p><a:fld type="slidenum"><a:t>1</a:t></a:fld></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`,
		"ppt/slides/_rels/slide2.xml.rels", `<Relationships `+relsNS+`><Relationship Id="rId1" Type="`+relType+`notesSlide" Target="../notesSlides/notesSlide1.xml"/></Relationships>`,
		"ppt/notesSlides/notesSlide1.xml", `<p:notes `+slideNS+`><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:fld type="slidenum"><a:t>1</a:t></a:fld></a:p>`+
			`<a:p><a:r><a:t>Speak slowly</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:notes>`,
		"ppt/slides/slide1.xml", `<p:sld `+slideNS+`><p:cSld><p:spTree><p:graphicFrame><a:graphic><a:graphicData><a:tbl>`+
			`<a:tr><a:tc><a:txBody><a:p><a:r><a:t>A</a:t></a:r></a:p></a:txBody></a:tc><a:tc><a:txBody><a:p><a:r><a:t>B</a:t></a:r></a:p></a:txBody></a:tc></a:tr>`+
			`</a:tbl></a:graphicData></a:graphic></p:graphicFrame></p:spTree></p:cSld></p:sld>`)
	expect(t, "a presentation", readOK(t, deck, documents.Request{Name: "brief.pptx"}), "pptx",
		"PowerPoint presentation, 2 slides. Slides 1-2 follow.\n\n--- slide 1 ---\n## Mission\nHold the bridge\nuntil 0600\nNotes: Speak slowly\n\n--- slide 2 ---\n| A | B |\n")
}

func TestReadOpenDocumentFiles(t *testing.T) {
	odf := func(mimetype, body string) []byte {
		return zipped(t, "mimetype", mimetype, "content.xml", `<office:document-content `+odfNS+`><office:automatic-styles>`+
			`<number:date-style><number:text>/</number:text></number:date-style></office:automatic-styles><office:body>`+body+`</office:body></office:document-content>`)
	}
	expect(t, "an OpenDocument text", readOK(t, odf("application/vnd.oasis.opendocument.text", `<office:text>`+
		`<text:tracked-changes><text:changed-region><text:deletion><text:p>removed words</text:p></text:deletion></text:changed-region></text:tracked-changes>`+
		`<text:h text:outline-level="2">Orders</text:h>`+
		`<text:p>Move<text:s text:c="3"/>out<text:tab/>now<text:line-break/>quietly<office:annotation><text:p>secret note</text:p></office:annotation></text:p>`+
		`<text:list><text:list-item><text:p>check radios</text:p></text:list-item></text:list>`+
		`<text:p>See<text:note><text:note-citation>1</text:note-citation><text:note-body><text:p>footnote</text:p></text:note-body></text:note> here</text:p>`+
		`<table:table table:name="T"><table:table-row><table:table-cell><text:p>x</text:p></table:table-cell><table:covered-table-cell/>`+
		`<table:table-cell table:number-columns-repeated="3"/></table:table-row></table:table></office:text>`), documents.Request{}), "odt",
		"OpenDocument text.\n\n## Orders\nMove   out\tnow\nquietly\n- check radios\nSee here\n| x |\n")
	expect(t, "an OpenDocument spreadsheet", readOK(t, odf("application/vnd.oasis.opendocument.spreadsheet", `<office:spreadsheet>`+
		`<table:table table:name="Sheet A"><table:table-row><table:table-cell><text:p>1</text:p></table:table-cell><table:table-cell><text:p>2</text:p></table:table-cell></table:table-row>`+
		`<table:table-row table:number-rows-repeated="1000"><table:table-cell table:number-columns-repeated="1024"/></table:table-row></table:table>`+
		`<table:table table:name="Sheet B"><table:table-row><table:table-cell><text:p>b</text:p></table:table-cell></table:table-row></table:table></office:spreadsheet>`), documents.Request{}), "ods",
		"OpenDocument spreadsheet, 2 sheets. Sheets 1-2 follow.\n\n--- sheet 1: Sheet A ---\n| 1 | 2 |\n\n--- sheet 2: Sheet B ---\n| b |\n")
	expect(t, "an OpenDocument presentation", readOK(t, odf("application/vnd.oasis.opendocument.presentation", `<office:presentation>`+
		`<draw:page draw:name="Intro"><draw:frame><draw:text-box><text:p>Welcome</text:p></draw:text-box></draw:frame><presentation:notes><draw:page-thumbnail/>`+
		`<draw:frame><draw:text-box><text:p>say hi</text:p></draw:text-box></draw:frame></presentation:notes></draw:page>`+
		`<draw:page draw:name="page2"><draw:frame><draw:text-box><text:p>Bye</text:p></draw:text-box></draw:frame></draw:page></office:presentation>`), documents.Request{Pages: "1-2"}), "odp",
		"OpenDocument presentation, 2 slides. Slides 1-2 follow.\n\n--- slide 1: Intro ---\nWelcome\nsay hi\n\n--- slide 2: page2 ---\nBye\n")
}

func TestReadEPUBFollowsTheSpine(t *testing.T) {
	book := zipped(t,
		"mimetype", "application/epub+zip",
		"META-INF/container.xml", `<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`,
		"OEBPS/content.opf", `<package xmlns="http://www.idpf.org/2007/opf"><manifest><item id="c1" href="Text/ch%201.xhtml" media-type="application/xhtml+xml"/>`+
			`<item id="c2" href="Text/ch2.xhtml" media-type="application/xhtml+xml"/><item id="css" href="s.css" media-type="text/css"/></manifest>`+
			`<spine><itemref idref="c2"/><itemref idref="css"/><itemref idref="c1"/></spine></package>`,
		"OEBPS/Text/ch 1.xhtml", `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>T</title><style>p { color: red }</style></head><body><h1>One</h1>`+
			"<p>Alpha&nbsp;beta &amp; gamma</p><pre>  indented\n    more</pre><ul><li>first</li><li><p>second</p></li></ul>"+
			`<table><tr><td>a</td><td>b</td></tr></table><p>line<br/>break</p></body></html>`,
		"OEBPS/Text/ch2.xhtml", `<html xmlns="http://www.w3.org/1999/xhtml"><body><h2>Two</h2><p>Second chapter</p><script>alert(1)</script></body></html>`)
	expect(t, "an EPUB book", readOK(t, book, documents.Request{Name: "book.epub"}), "epub",
		"EPUB book, 2 chapters. Chapters 1-2 follow.\n\n--- chapter 1 ---\n## Two\nSecond chapter\n\n--- chapter 2 ---\n"+
			"# One\nAlpha\u00a0beta & gamma\nindented\n    more\n- first\n- second\n| a | b |\nline\nbreak\n")
}

func TestReadHWPXReadsSectionsInOrder(t *testing.T) {
	section := func(body string) string { return `<hs:sec ` + hwpxNS + `>` + body + `</hs:sec>` }
	doc := zipped(t,
		"mimetype", "application/hwp+zip",
		"Contents/section10.xml", section(`<hp:p><hp:run><hp:t>열한째</hp:t></hp:run></hp:p>`),
		"Contents/section0.xml", section(`<hp:p><hp:run><hp:t>첫째<hp:tab/>칸</hp:t></hp:run></hp:p>`+
			`<hp:p><hp:run><hp:tbl><hp:tr><hp:tc><hp:subList><hp:p><hp:run><hp:t>가</hp:t></hp:run></hp:p></hp:subList></hp:tc>`+
			`<hp:tc><hp:subList><hp:p><hp:run><hp:t>나</hp:t></hp:run></hp:p></hp:subList></hp:tc></hp:tr></hp:tbl></hp:run></hp:p>`),
		"Contents/section2.xml", section(`<hp:p><hp:run><hp:t>셋째</hp:t></hp:run></hp:p>`),
		"Contents/section1.xml", section(`<hp:p><hp:run><hp:t>둘째<hp:lineBreak/>줄</hp:t></hp:run></hp:p>`))
	expect(t, "an HWPX document", readOK(t, doc, documents.Request{Name: "report.hwpx"}), "hwpx",
		"HWPX document.\n\n첫째\t칸\n| 가 | 나 |\n\n둘째\n줄\n\n셋째\n\n열한째\n")
}

func TestReadSplitsALongDocumentIntoParts(t *testing.T) {
	var body strings.Builder
	for i := range 1100 {
		fmt.Fprintf(&body, `<w:p><w:r><w:t>para %04d %s</w:t></w:r></w:p>`, i, strings.Repeat("x", 990))
	}
	doc := zipped(t, "word/document.xml", `<w:document `+wordNS+`><w:body>`+body.String()+`</w:body></w:document>`)
	result := readOK(t, doc, documents.Request{})
	if !strings.HasPrefix(result.Text, "Word document, 2 parts. Part 1 follows.\n\n--- part 1 ---\npara 0000 ") || strings.Contains(result.Text, "para 1099 ") ||
		!strings.HasSuffix(result.Text, "\nPart 2 was left out to stay within 1 MiB of text; read it with pages \"2\".\n") || len(result.Text) > documents.MaxTextBytes {
		t.Fatalf("a long Word document read by default: %d bytes, %q ... %q", len(result.Text), result.Text[:120], result.Text[len(result.Text)-120:])
	}
	result = readOK(t, doc, documents.Request{Pages: "2"})
	if !strings.HasPrefix(result.Text, "Word document, 2 parts. Part 2 follows.\n") || !strings.Contains(result.Text, "para 1099 ") || strings.Contains(result.Text, "para 0000 ") {
		t.Fatalf("part 2: %q", result.Text[:120])
	}
}

func TestReadZipRefusesOtherArchivesAndOversizedParts(t *testing.T) {
	if _, err := documents.Read(t.Context(), zipped(t, "notes.txt", "hello"), documents.Request{}); !errors.Is(err, documents.ErrUnsupported) ||
		!strings.Contains(err.Error(), "a zip archive of 1 file") {
		t.Fatalf("a zip of a text file: %v", err)
	}
	if _, err := documents.Read(t.Context(), append([]byte("PK\x03\x04"), make([]byte, 40)...), documents.Request{}); !errors.Is(err, documents.ErrDocument) {
		t.Fatalf("a damaged zip: %v", err)
	}
	var bomb bytes.Buffer
	writer := zip.NewWriter(&bomb)
	w, err := writer.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(make([]byte, 64<<20+1)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := documents.Read(t.Context(), bomb.Bytes(), documents.Request{}); !errors.Is(err, documents.ErrDocument) ||
		!strings.Contains(err.Error(), "over 64 MiB unpacked") {
		t.Fatalf("a part that unpacks past 64 MiB: %v", err)
	}
}

func TestReadNotebookShowsCellsAndOutputs(t *testing.T) {
	png := picture(t, "png", 40, 30)
	encoded := base64.StdEncoding.EncodeToString(png)
	encoded = encoded[:20] + "\n" + encoded[20:]
	none := map[string]any{}
	data, err := json.Marshal(map[string]any{"nbformat": 4, "nbformat_minor": 5,
		"metadata": map[string]any{"kernelspec": map[string]any{"language": "python", "name": "python3"}},
		"cells": []any{
			map[string]any{"cell_type": "markdown", "metadata": none, "source": []string{"# Title\n", "Some *text*"}},
			map[string]any{"cell_type": "code", "execution_count": 3, "metadata": none, "source": "print('hi')\n1+1", "outputs": []any{
				map[string]any{"output_type": "stream", "name": "stdout", "text": []string{"hi\n"}},
				map[string]any{"output_type": "execute_result", "execution_count": 3, "metadata": none, "data": map[string]any{"text/plain": []string{"2"}, "text/html": []string{"<b>2</b>"}}},
				map[string]any{"output_type": "display_data", "metadata": none, "data": map[string]any{"image/png": encoded, "text/plain": []string{"<Figure size 40x30>"}}},
				map[string]any{"output_type": "display_data", "metadata": none, "data": map[string]any{"application/vnd.jupyter.widget-view+json": map[string]any{"model_id": "x"}}},
				map[string]any{"output_type": "stream", "name": "stdout", "text": strings.Repeat("x", 20000)},
			}},
			map[string]any{"cell_type": "code", "execution_count": nil, "metadata": none, "source": []string{"raise ValueError('bad')"}, "outputs": []any{
				map[string]any{"output_type": "error", "ename": "ValueError", "evalue": "bad", "traceback": []string{"\x1b[0;31mValueError\x1b[0m: bad"}},
			}},
		}})
	if err != nil {
		t.Fatal(err)
	}
	cell2 := func(picture string) string {
		return "\n--- cell 2: code [3] ---\nprint('hi')\n1+1\nOutput:\nhi\n2\n" + picture + "\n[application/vnd.jupyter.widget-view+json output]\n" +
			strings.Repeat("x", 16<<10) + "\n[... 3616 more bytes of output]\n"
	}
	cell3 := "\n--- cell 3: code ---\nraise ValueError('bad')\nOutput:\nValueError: bad\n"
	note := "\n[Shown as cells; edit_file and write_file work on the notebook's JSON.]\n"
	result := readOK(t, data, documents.Request{Name: "work/analysis.ipynb"})
	expect(t, "a notebook", result, "ipynb", "Jupyter notebook (python), 3 cells. Cells 1-3 follow.\n\n--- cell 1: markdown ---\n# Title\nSome *text*\n"+
		cell2("[picture: image/png; read with images:true to see it]")+cell3+note)
	if len(result.Pictures) != 0 {
		t.Fatalf("a notebook read without images attached %d pictures", len(result.Pictures))
	}
	result = readOK(t, data, documents.Request{Name: "analysis.ipynb", Pages: "2-3", Images: true})
	expect(t, "cells 2-3 with images", result, "ipynb", "Jupyter notebook (python), 3 cells. Cells 2-3 follow.\n"+cell2("[picture: image/png, attached]")+cell3+note)
	if len(result.Pictures) != 1 || result.Pictures[0].Name != "cell-2-1.png" || result.Pictures[0].MediaType != "image/png" || !bytes.Equal(result.Pictures[0].Data, png) {
		t.Fatalf("notebook pictures: %+v", result.Pictures)
	}
	if _, err := documents.Read(t.Context(), data, documents.Request{Name: "analysis.ipynb", Pages: "4"}); !errors.Is(err, documents.ErrRequest) {
		t.Fatalf("cell 4 of 3: %v", err)
	}
	if result := readOK(t, []byte("{not json"), documents.Request{Name: "broken.ipynb"}); result.Kind != "text" {
		t.Fatalf("a broken notebook read as %q", result.Kind)
	}
	if result := readOK(t, data, documents.Request{Name: "analysis.json"}); result.Kind != "text" {
		t.Fatalf("notebook JSON under another name read as %q", result.Kind)
	}
}
