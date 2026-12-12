package server_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/url"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/images"
)

func TestCapabilityImageOwnershipCannotBeClaimedByHash(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	a, b := canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	clientA := f.register(t, a, "read", "control", "submit")
	clientB := f.register(t, b, "read", "control", "submit")
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	upload := struct {
		Name string `json:"name"`
		Data []byte `json:"data"`
	}{"sample.png", encoded.Bytes()}
	data := f.call(t, clientA.Token, "POST", "/v1/images?workspace="+url.QueryEscape(a), upload, 201)
	var ref images.Ref
	if err := json.Unmarshal(data, &ref); err != nil {
		t.Fatal(err)
	}
	f.call(t, clientA.Token, "GET", "/v1/images/"+ref.ID+"?workspace="+url.QueryEscape(a), nil, 200)
	for _, workspace := range []string{a, b, ""} {
		f.call(t, clientB.Token, "GET", "/v1/images/"+ref.ID+"?workspace="+url.QueryEscape(workspace), nil, 403)
	}
	request := scopedRequest(b, "guessed-image")
	request.Images = []images.Ref{ref}
	f.call(t, clientB.Token, "POST", "/v1/runs", request, 403)
	draft := drafts.Change{Key: drafts.Key{Workspace: b}, RequestID: "guessed-draft", Images: &request.Images}
	f.call(t, clientB.Token, "PUT", "/v1/drafts", draft, 403)
	f.call(t, clientB.Token, "POST", "/v1/images?workspace="+url.QueryEscape(b), upload, 201)
	run := f.submit(t, clientB.Token, request)
	if final := waitCapabilityRun(t, f.engine, run.ID); final.State != core.Completed {
		t.Fatal("uploading actual bytes did not establish ownership", final.State, final.Error)
	}
}
