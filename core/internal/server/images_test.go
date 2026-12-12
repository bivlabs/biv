package server_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func TestImageHTTPUploadAndDraftReferencesUseStoredBytes(t *testing.T) {
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	host := httptest.NewServer(operatorHandler(t, engine))
	t.Cleanup(host.Close)
	call := func(method, path string, body any, status int) []byte {
		t.Helper()
		var encoded []byte
		if body != nil {
			var err error
			encoded, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		request, err := http.NewRequestWithContext(t.Context(), method, host.URL+path, bytes.NewReader(encoded))
		if err != nil {
			t.Fatal(err)
		}
		response, err := host.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(response.Body)
		closeErr := response.Body.Close()
		if readErr != nil || closeErr != nil || response.StatusCode != status {
			t.Fatalf("%s %s: %d %s %v %v", method, path, response.StatusCode, data, readErr, closeErr)
		}
		return data
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewNRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	upload := struct {
		Name string `json:"name"`
		Data []byte `json:"data"`
	}{"sample.png", picture.Bytes()}
	var ref images.Ref
	if err := json.Unmarshal(call("POST", "/v1/images", upload, 201), &ref); err != nil {
		t.Fatal(err)
	}
	var downloaded struct {
		Image images.Ref `json:"image"`
		Data  []byte     `json:"data"`
	}
	if err := json.Unmarshal(call("GET", "/v1/images/"+ref.ID, nil, 200), &downloaded); err != nil ||
		!bytes.Equal(downloaded.Data, picture.Bytes()) || downloaded.Image.ID != ref.ID {
		t.Fatalf("stored image response changed: %+v %v", downloaded.Image, err)
	}
	refs := []images.Ref{ref}
	change := drafts.Change{Key: drafts.Key{Workspace: "/work"}, RequestID: "attach", Images: &refs}
	call("PUT", "/v1/drafts", change, 200)
	var draft drafts.Record
	if err := json.Unmarshal(call("GET", "/v1/drafts?workspace=/work", nil, 200), &draft); err != nil ||
		draft.Revision != 1 || !reflect.DeepEqual(draft.Images, refs) {
		t.Fatalf("draft did not retain uploaded image: %+v %v", draft, err)
	}
	change.RequestID, change.ExpectedRevision = "missing", 1
	refs[0].ID = strings.Repeat("0", 64)
	call("PUT", "/v1/drafts", change, 404)
	refs[0] = ref
	refs[0].Width++
	call("PUT", "/v1/drafts", change, 400)
}
