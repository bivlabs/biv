package browser

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

type fixtureSite struct {
	*httptest.Server
	cross       string
	holdStarted chan struct{}
	release     chan struct{}
	mutations   atomic.Int64
}

func newFixtureSite(t *testing.T) *fixtureSite {
	t.Helper()
	site := &fixtureSite{holdStarted: make(chan struct{}), release: make(chan struct{})}
	var once atomic.Bool
	mux := http.NewServeMux()
	page := func(path, body string) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, strings.ReplaceAll(body, "{{cross}}", site.cross))
		})
	}
	page("/{$}", `<!doctype html><html><head><title>Fixture index</title></head><body>
<nav><a href="https://go.dev/doc/">Go docs</a></nav>
<main><h1>Fixture heading</h1><article><p>Fixture article text.</p></article>
<label>Query <input type="text" value="first"></label><button>Send</button>
<input type="checkbox" checked aria-label="Remember"></main></body></html>`)
	page("/frames", `<!doctype html><html><head><title>Frames</title></head><body><h1>Frames</h1>
<iframe title="same" src="/frame-same" width="300" height="120"></iframe>
<iframe title="cross" src="{{cross}}/frame-cross" width="300" height="120"></iframe></body></html>`)
	page("/frame-same", `<!doctype html><html><body><button>Inside same</button></body></html>`)
	page("/frame-cross", `<!doctype html><html><body style="margin:0"><button style="width:120px;height:40px">Inside cross</button></body></html>`)
	page("/overlay", `<!doctype html><html><head><title>Overlay</title></head><body>
<button>Hidden action</button>
<div role="dialog" aria-label="Cookie banner" style="position:fixed;inset:0;background:rgba(0,0,0,.6)">
<button>Accept</button></div></body></html>`)
	page("/canvas", `<!doctype html><html><head><title>Canvas</title></head><body><p>Canvas page</p>
<canvas id="c" width="300" height="80" aria-label="Chart"></canvas><script>
const g = document.getElementById("c").getContext("2d");
g.fillStyle = "#c00"; g.font = "32px sans-serif"; g.fillText("CANVAS-42", 10, 50);
</script></body></html>`)
	page("/theme", `<!doctype html><html><head><title>Theme</title><meta name="viewport" content="width=device-width">
<style>body{margin:0;background:#fff;color:#000}@media (prefers-color-scheme: dark){body{background:#000;color:#fff}}
#box{position:absolute;left:40px;top:1500px;width:200px;height:100px;background:#00f}
#fine{position:absolute;left:0;top:0;font-size:6px}</style></head>
<body><p id="fine">Small print</p><div style="height:3000px"></div><div id="box" role="img" aria-label="Blue box"></div></body></html>`)
	page("/late", `<!doctype html><html><head><title>Late</title></head><body><p id="late">Waiting</p><script>
setTimeout(() => fetch("/hold").then(r => r.text()).then(t => { document.getElementById("late").textContent = t; }), 1500);
</script></body></html>`)
	mux.HandleFunc("GET /hold", func(w http.ResponseWriter, r *http.Request) {
		if once.CompareAndSwap(false, true) {
			close(site.holdStarted)
		}
		select {
		case <-site.release:
			io.WriteString(w, "Loaded late")
		case <-r.Context().Done():
		}
	})
	page("/post", `<!doctype html><html><head><title>Post</title></head><body><p>Posting</p><script>
fetch("/mutate", {method: "POST", body: "must not arrive"}).catch(() => {});
</script></body></html>`)
	mux.HandleFunc("/mutate", func(http.ResponseWriter, *http.Request) { site.mutations.Add(1) })
	site.Server = httptest.NewServer(mux)
	site.cross = strings.Replace(site.URL, "127.0.0.1", "localhost", 1)
	t.Cleanup(func() {
		select {
		case <-site.release:
		default:
			close(site.release)
		}
		site.Close()
	})
	return site
}

func TestFixtureSiteServesEveryStageZeroPage(t *testing.T) {
	site := newFixtureSite(t)
	for path, marker := range map[string]string{
		"/": "Fixture heading", "/frames": site.cross + "/frame-cross", "/frame-same": "Inside same",
		"/frame-cross": "Inside cross", "/overlay": "Cookie banner", "/canvas": "CANVAS-42",
		"/theme": "prefers-color-scheme: dark", "/late": "/hold", "/post": "/mutate",
	} {
		response, err := http.Get(site.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		if err := errors.Join(err, response.Body.Close()); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK || !strings.Contains(string(body), marker) {
			t.Errorf("%s: status %d without %q", path, response.StatusCode, marker)
		}
	}
	if site.mutations.Load() != 0 {
		t.Fatal("a page fetch reached the write endpoint")
	}
}
