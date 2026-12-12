//go:build browser_live

package browser

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestLocalObservationBlocksExternalResourcesAndPageScripts(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	defer server.Close()
	manager := liveManager(t)
	html := fmt.Sprintf(`<!doctype html><html><body><p id="source">Original text</p>
<img src="%s/image"><script>document.getElementById("source").textContent="Executed";fetch("%s/write",{method:"POST"})</script>
</body></html>`, server.URL, server.URL)
	result, err := manager.Observe(t.Context(), HTMLRequest{HTML: html, Width: 400, Height: 900})
	if err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 0 || strings.Contains(result.Text, "Executed") ||
		!strings.Contains(result.Text, "Original text") || result.Blocked != 1 ||
		result.Complete || !result.Settled || result.Profile != "" || result.Mode != "local" {
		t.Fatalf("offline observation executed code, reached a resource or hid partial output: %+v requests=%d", result, requests.Load())
	}
}
