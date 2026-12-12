package core

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/artifactcheck"
	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

type promisePage struct {
	store               map[string]bool
	value               bool
	url, origin, digest string
	record              func(*BrowserAction)
}

func (p *promisePage) open() {
	p.value = p.store[p.origin]
	p.record(&BrowserAction{Action: "open", URL: p.url, Page: &browser.PageInfo{URL: p.url, RequestedURL: p.url, Mode: "dev", Settled: true, DocumentSHA256: p.digest}, Server: &BrowserDevServer{ProcessID: "proc", RunID: "run", Origin: p.origin, Port: 8080}})
}
func (p *promisePage) wait(condition string) {
	met := p.value
	if condition == "text_gone" {
		met = !met
	}
	r := &BrowserAction{Action: "wait", URL: p.url, Wait: &browser.WaitResult{URL: p.url, Value: "entry", Condition: condition, Met: met, Limit: 1000, ElapsedMS: 1000}}
	if !met {
		r.Error = "fixture timeout"
	}
	p.record(r)
}
func (p *promisePage) interact(save bool) {
	p.open()
	p.wait("text_gone")
	p.value = true
	if save {
		p.store[p.origin] = true
	}
	p.record(&BrowserAction{Action: "act", URL: p.url, Target: &browser.Target{Name: "Submit"}, Act: &BrowserActRecord{Action: "click", Settled: true}})
	p.wait("text")
	p.open()
	p.wait("text")
}

func promiseBook(t *testing.T, b int) []byte {
	t.Helper()
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, part := range []struct{ name, body string }{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`},
		{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Target="xl/workbook.xml" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument"/></Relationships>`},
		{"xl/workbook.xml", `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Data" sheetId="1" r:id="r1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Target="worksheets/sheet1.xml" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet"/></Relationships>`},
		{"xl/worksheets/sheet1.xml", fmt.Sprintf(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1"><c r="A1"><v>3</v></c><c r="B1"><v>%d</v></c><c r="C1"><f>SUM(A1:B1)</f><v>8</v></c></row></sheetData></worksheet>`, b)},
	} {
		f, err := z.Create(part.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = fmt.Fprint(f, part.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func promisePDF(text string) []byte {
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	stream := "BT /F1 18 Tf 10 50 Td (" + text + ") Tj ET"
	objects := []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>", "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 5 0 R /Resources << /Font << /F1 4 0 R >> >> >>", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>", fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream)}
	var offsets []int
	for i, o := range objects {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := out.Len()
	fmt.Fprint(&out, "xref\n0 6\n0000000000 65535 f \n")
	for _, offset := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref)
	return out.Bytes()
}

func TestPromiseCheckMustMatchLastArtifact(t *testing.T) {
	for _, kind := range []string{"page", "workbook", "json", "text", "pdf", "exhausted", "stale", "wrong-route"} {
		t.Run(kind, func(t *testing.T) {
			j, err := openJournal(filepath.Join(t.TempDir(), "run.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := j.close(); err != nil {
					t.Error(err)
				}
			})
			q := Request{Workspace: t.TempDir(), Mode: "work", Loop: LoopRequest{Version: 1}}
			run := Run{ID: "run", SessionID: "run", State: Running, Request: q}
			e := &Engine{runs: map[RunID]*activeRun{run.ID: {journal: j, ctx: t.Context()}}}
			add := func(ev Event) uint64 {
				t.Helper()
				if err := j.append(ev); err != nil {
					t.Fatal(err)
				}
				return j.run.Sequence
			}
			add(Event{Kind: "state", Run: &run})
			c := artifactcheck.Criterion{ID: "criterion", Target: "data.json", Kind: "json", Selector: "/value", Expected: `"right"`}
			var before, after = []byte(`{"value":"wrong"}`), []byte(`{"value":"right"}`)
			switch kind {
			case "text":
				c.Kind, c.Target, c.Selector, c.Expected = "text", "value.txt", "", "right"
				before, after = []byte("wrong"), []byte("right")
			case "pdf":
				c.Kind, c.Target, c.Selector, c.Expected = "pdf", "result.pdf", "1", "right"
				before, after = promisePDF("wrong"), promisePDF("right")
			case "page", "wrong-route", "stale":
				c.Kind, c.Target, c.Selector, c.Expected = "page", "entry.html", "Submit", "entry"
				before, after = []byte("<main>v1</main>"), []byte("<main>v2</main>")
			case "workbook":
				c.Kind, c.Target, c.Selector, c.Expected = "workbook", "sheet.xlsx", "Data!C1", "8"
				before, after = promiseBook(t, 2), promiseBook(t, 5)
			}
			b := looprules.Brief{Kind: looprules.Change, Scale: looprules.SmallChange, Goal: "G", GoalID: "goal", ForWhom: "U", DoneWhen: []string{"output"}, FinishIDs: []string{c.ID}, Checks: []artifactcheck.Criterion{c}}
			if err := b.Validate(); err != nil {
				t.Fatal(err)
			}
			add(Event{Kind: "brief", Brief: &b})
			var latest uint64
			write := func(data []byte) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(q.Workspace, c.Target), data, 0600); err != nil {
					t.Fatal(err)
				}
				latest = add(Event{Kind: "file_write_finished", File: &FileWriteEvidence{ToolCallID: "write", Path: c.Target, Outcome: "applied", After: &evidence.Entry{SHA256: artifactcheck.Digest(data)}}})
			}
			page := promisePage{origin: "http://127.0.0.1:8080", store: map[string]bool{}, record: func(r *BrowserAction) { add(Event{Kind: "browser_action", BrowserAction: r}) }}
			page.url = page.origin + "/entry.html"
			write(before)
			zero := 0
			latest = add(Event{Kind: "command_finished", Command: &CommandEvidence{Receipt: tools.CommandReceipt{Argv: []string{"go", "test"}, Outcome: "exited", ExitCode: &zero, OutputState: "complete"}}})
			want := "fail"
			if c.Kind == "page" {
				page.digest = artifactcheck.Digest(before)
				if kind == "wrong-route" {
					page.url = page.origin + "/other"
					want = "unchecked"
				}
				page.interact(kind != "page")
				if kind == "stale" {
					write(before)
					want = "unchecked"
				}
			}
			judge := func(data []byte, outcome string, repair, unknown bool) {
				t.Helper()
				add(Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "Result"}})
				settled, err := e.finishTurn(t.Context(), j, &contextState{}, workFinal{}, nil, false)
				if err != nil || settled == repair {
					t.Fatalf("settled=%v repair=%v err=%v", settled, repair, err)
				}
				sequences := j.index.selected["completion_verdict"]
				if len(sequences) == 0 {
					t.Fatal("no verdict")
				}
				v, err := j.eventLocked(sequences[len(sequences)-1])
				if err != nil {
					t.Fatal(err)
				}
				if v.CompletionVerdict.Repair != repair || len(v.CompletionVerdict.Checks) != 1 {
					t.Fatalf("verdict=%+v", v.CompletionVerdict)
				}
				r := v.CompletionVerdict.Checks[0]
				if r.ID != c.ID || r.Target != c.Target || r.Digest != artifactcheck.Digest(data) || r.Outcome != outcome || r.LastWrite != latest || (outcome != "unchecked" && (r.Sequence <= latest || r.Sequence > v.Sequence)) || r.UnknownSource != unknown {
					t.Fatalf("receipt=%+v last=%d want=%s", r, latest, outcome)
				}
			}
			judge(before, want, true, kind != "stale")
			if kind == "exhausted" {
				judge(before, want, true, true)
				judge(before, want, false, true)
				return
			}
			latest = add(Event{Kind: "task_result", TaskResult: &TaskResult{Run: Run{ID: "child", State: Completed}}})
			if c.Kind == "page" {
				judge(before, "unchecked", true, true)
			}
			write(after)
			if c.Kind == "page" {
				page.url = page.origin + "/entry.html"
				page.digest = artifactcheck.Digest(after)
				delete(page.store, page.origin)
				page.interact(true)
			}
			judge(after, "pass", false, false)
		})
	}
}
