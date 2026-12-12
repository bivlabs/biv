package rpc_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"testing"

	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/protocolschema"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestRecordedUpload(t *testing.T) {
	boot := func() *recording {
		return newRecording(t, bootRecording(t, recordingDir(t), answerRecording{}, flowCredentials{}, flowSettings{lang: present.English, upload: true}))
	}
	if os.Getenv("BIV_UPLOAD_RECORDING_UPDATE") == "1" {
		recordUpload(t, boot())
	}
	r := boot()
	r.before = func(s flowStep) {
		if s.Dir == "to_engine" {
			if err := protocolschema.Validate(s.Msg.Method, "params", s.Msg.Params); err != nil {
				t.Fatal(err)
			}
		}
	}
	var final p.BlobUploadResult
	r.after = func(_ flowStep, m p.Message) {
		if m.ID == "finish" && m.Kind() == p.KindResponse {
			if err := json.Unmarshal(m.Result, &final); err != nil {
				t.Fatal(err)
			}
		}
	}
	r.run(t, "upload")
	runs := r.engine.List()
	if len(runs) != 1 || len(runs[0].Request.Images) != 1 {
		t.Fatal("turn did not admit the uploaded attachment")
	}
	ref := runs[0].Request.Images[0]
	if p.BlobRef("blob:"+ref.ID) != final.Ref || int64(ref.Bytes) != final.Received || ref.MediaType != "image/png" {
		t.Fatalf("admitted image %+v does not match upload receipt %+v", ref, final)
	}
}

func recordUpload(t *testing.T, r *recording) {
	t.Helper()
	c := r.dial(t)
	var trace bytes.Buffer
	completed := false
	trace.WriteString("{\"conn\":\"a\",\"event\":\"connect\"}\n")
	record := func(dir string, m p.Message) {
		t.Helper()
		if m.Method == "turn/completed" {
			completed = true
		}
		m.JSONRPC = "2.0"
		if err := json.NewEncoder(&trace).Encode(map[string]any{"conn": "a", "dir": dir, "msg": m}); err != nil {
			t.Fatal(err)
		}
	}
	call := func(id, method string, params any) json.RawMessage {
		t.Helper()
		c.send(t, id, method, params)
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		record("to_engine", p.Message{ID: id, Method: method, Params: raw})
		for {
			m := flowRead(t, c, method)
			record("to_screen", m)
			if m.Kind() == p.KindNotification {
				continue
			}
			if m.Error != nil || m.ID != id {
				t.Fatalf("%s: %+v", method, m)
			}
			return m.Result
		}
	}
	call("init", "session/initialize", p.InitializeParams{Protocol: p.Version, Credential: r.issued.Token,
		Client: p.ClientInfo{Name: "Biv", Version: "1"}, Features: p.Features})
	call("attach", "session/attach", p.AttachParams{})
	var thread p.ThreadResult
	if err := json.Unmarshal(call("thread", "thread/start", p.ThreadStartParams{RequestKey: "new", Workspace: r.ws}), &thread); err != nil {
		t.Fatal(err)
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewGray(image.Rect(0, 0, 2, 1))); err != nil {
		t.Fatal(err)
	}
	data := picture.Bytes()
	q := p.BlobUploadParams{RequestKey: "prefix", Thread: thread.Thread.ID, Type: "image/png",
		Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Data: data[:16]}
	call("prefix", "blob/upload", q)
	q.RequestKey, q.Offset, q.Data, q.Last = "finish", 16, data[16:], true
	var result p.BlobUploadResult
	if err := json.Unmarshal(call("finish", "blob/upload", q), &result); err != nil {
		t.Fatal(err)
	}
	call("turn", "turn/start", p.TurnStartParams{Thread: q.Thread, RequestKey: "turn", Text: "Describe this image.", Attachments: []p.BlobRef{result.Ref}})
	for !completed {
		m := flowRead(t, c, "")
		record("to_screen", m)
	}
	trace.WriteString("{\"conn\":\"a\",\"event\":\"disconnect\"}\n")
	masked := bytes.ReplaceAll(trace.Bytes(), []byte(r.issued.Token), []byte("test-credential"))
	masked = bytes.ReplaceAll(masked, []byte(r.ws), []byte("/work/field-notes"))
	if err := os.WriteFile("../../../protocol/testdata/flows/upload.jsonl", masked, 0644); err != nil {
		t.Fatal(err)
	}
}
