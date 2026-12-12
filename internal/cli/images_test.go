package cli_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func imageFixture(t *testing.T) ([]byte, protocol.ImageRef) {
	t.Helper()
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewNRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	data := encoded.Bytes()
	return data, protocol.ImageRef{ID: fmt.Sprintf("%x", sha256.Sum256(data)), Name: "sample.png",
		MediaType: "image/png", Bytes: len(data), Width: 2, Height: 3}
}

func TestImageOnlySubmissionUploadsExplicitFileAndRejectsDroppedReference(t *testing.T) {
	for _, drop := range []bool{false, true} {
		t.Run(fmt.Sprint(drop), func(t *testing.T) {
			data, ref := imageFixture(t)
			path := filepath.Join(t.TempDir(), ref.Name)
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			var receipt string
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/images":
					var upload struct {
						Name string `json:"name"`
						Data []byte `json:"data"`
					}
					if err := json.NewDecoder(r.Body).Decode(&upload); err != nil ||
						upload.Name != ref.Name || !bytes.Equal(upload.Data, data) {
						t.Errorf("upload changed the selected file: %+v %v", upload, err)
						w.WriteHeader(400)
						return
					}
					body, err := json.Marshal(ref)
					if err != nil {
						t.Error(err)
						return
					}
					sendJSON(t, w, string(body))
				case "/v1/runs":
					var request protocol.Request
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil ||
						request.Prompt != "" || !slices.Equal(request.Images, []protocol.ImageRef{ref}) {
						t.Errorf("image-only request changed: %+v %v", request, err)
						w.WriteHeader(400)
						return
					}
					if drop {
						request.Images = nil
					}
					body, err := json.Marshal(request)
					if err != nil {
						t.Error(err)
						return
					}
					receipt = `{"id":"image-run","state":"running","sequence":1,"request":` + string(body) + `,"future":9007199254740993}`
					sendJSON(t, w, receipt)
				default:
					t.Errorf("unexpected operation: %s", r.URL)
					w.WriteHeader(404)
				}
			})
			output, err := h.run(bounded(t), "plan", "--provider", "openai", "--auth", "oauth",
				"--model", "selected", "--image", path, "--detach")
			if drop {
				if !errors.Is(err, protocol.ErrProtocol) {
					t.Fatalf("dropped image was accepted: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			equalJSON(t, output, receipt)
		})
	}
}

func TestDownloadedImageVerifiesBytesAndRetainsUnknownFields(t *testing.T) {
	data, ref := imageFixture(t)
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint(changed), func(t *testing.T) {
			descriptor, err := json.Marshal(ref)
			if err != nil {
				t.Fatal(err)
			}
			descriptor = append(descriptor[:len(descriptor)-1], []byte(`,"native":{"integer":9007199254740993}}`)...)
			body := data
			if changed {
				body = append([]byte(nil), data...)
				body[len(body)-1] ^= 1
			}
			payload, err := json.Marshal(struct {
				Image  json.RawMessage `json:"image"`
				Data   []byte          `json:"data"`
				Future string          `json:"future"`
			}{descriptor, body, "kept"})
			if err != nil {
				t.Fatal(err)
			}
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/v1/images/"+ref.ID {
					t.Errorf("unexpected image request: %s %s", r.Method, r.URL)
				}
				sendJSON(t, w, string(payload))
			})
			got, err := client.New(h.socket).Image(bounded(t), t.TempDir(), ref.ID)
			if changed {
				if !errors.Is(err, protocol.ErrProtocol) {
					t.Fatalf("changed image accepted: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			roundtrip, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			equalJSON(t, roundtrip, string(payload))
		})
	}
}

func TestImageSteerCLIUsesUploadedReferenceAndKeepsReceipt(t *testing.T) {
	data, ref := imageFixture(t)
	path := filepath.Join(t.TempDir(), ref.Name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	receipt := `{"run_id":"run_1","request_id":"image-steer","sequence":9,"native":{"integer":9007199254740993}}`
	workspace := t.TempDir()
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/runs/run_1" {
			sendJSON(t, w, fmt.Sprintf(`{"id":"run_1","state":"running","sequence":8,"request":{"workspace":%q}}`, workspace))
			return
		}
		if r.URL.Path == "/v1/images" {
			if r.URL.Query().Get("workspace") != workspace {
				http.Error(w, "image does not belong to the selected run's workspace", http.StatusForbidden)
				return
			}
			body, err := json.Marshal(ref)
			if err != nil {
				t.Error(err)
				return
			}
			sendJSON(t, w, string(body))
			return
		}
		if r.URL.Path != "/v1/runs/run_1/instructions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		var instruction protocol.Instruction
		if err := json.NewDecoder(r.Body).Decode(&instruction); err != nil ||
			instruction.Text != "" || !slices.Equal(instruction.Images, []protocol.ImageRef{ref}) {
			t.Errorf("image instruction changed: %+v %v", instruction, err)
			w.WriteHeader(400)
			return
		}
		sendJSON(t, w, receipt)
	})
	output, err := h.run(bounded(t), "steer", "--request-id", "image-steer", "--image", path, "run_1")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output, `{"state":"delivered",`+receipt[1:])
}

func TestImageFlagRefusalsKeepTheirText(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	large, moving := filepath.Join(dir, "large.png"), filepath.Join(dir, "moving.gif")
	var frames bytes.Buffer
	palette := color.Palette{color.Black, color.White}
	if err := gif.EncodeAll(&frames, &gif.GIF{Delay: []int{10, 10},
		Image: []*image.Paletted{image.NewPaletted(image.Rect(0, 0, 2, 2), palette), image.NewPaletted(image.Rect(0, 0, 2, 2), palette)}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(moving, frames.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(large, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(large, 25<<20+1); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a refused image reached Biv: %s", r.URL)
		w.WriteHeader(500)
	})
	for path, refusal := range map[string]string{
		large:  "invalid run request: image must be a regular file at most 25 MiB",
		moving: "invalid run request: animated GIF images are not supported",
	} {
		_, err := h.run(bounded(t), "plan", "--provider", "openai", "--auth", "oauth",
			"--model", "selected", "--image", path, "--detach")
		if want := fmt.Sprintf("read image %q: %s", path, refusal); !errors.Is(err, protocol.ErrInvalid) || err.Error() != want {
			t.Fatalf("--image %s: %v, want %q", path, err, want)
		}
	}
}
