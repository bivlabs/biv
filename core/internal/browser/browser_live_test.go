//go:build browser_live

package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestChromiumRendersAndBlocksMutationRequests(t *testing.T) {
	var mutations atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mutate" {
			mutations.Add(1)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<html><body><p id="content">before</p><a href="https://go.dev/">Go</a><script>
document.getElementById("content").textContent="Rendered by Chromium";
fetch("/mutate", {method:"POST", body:"must not arrive"}).catch(()=>{});
</script></body></html>`)
	}))
	defer server.Close()
	m := liveManager(t)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	result, err := m.Read(ctx, Request{URL: server.URL, Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Text, "Rendered by Chromium") || result.FinalURL != server.URL+"/" ||
		!result.Settled || result.Blocked != 1 || result.Complete || mutations.Load() != 0 ||
		len(result.Links) != 1 || result.Links[0].URL != "https://go.dev/" || len(result.SHA256) != 64 {
		t.Fatalf("browser receipt mismatch: %+v mutations=%d", result, mutations.Load())
	}
	t.Logf("CHROMIUM_RENDER_OK mode=%s settled=%t blocked=%d mutations=%d", result.Mode, result.Settled, result.Blocked, mutations.Load())
}

func TestChromiumProfileRetainsOnlyItsOwnFixtureSession(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/seed" {
			http.SetCookie(w, &http.Cookie{Name: "fixture-session", Value: "local-only", Path: "/", MaxAge: 300})
			fmt.Fprint(w, "<body>Fixture session created</body>")
			return
		}
		cookie, err := r.Cookie("fixture-session")
		if err == nil && cookie.Value == "local-only" {
			fmt.Fprint(w, "<body>Fixture account view</body>")
		} else {
			fmt.Fprint(w, "<body>Fixture signed out view</body>")
		}
	}))
	defer server.Close()
	m := liveManager(t)
	if err := saveJSON(filepath.Join(m.root, "profiles", "fixture", "profile.json"),
		Profile{Name: "fixture", Origins: []string{server.URL}, Ready: true}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if _, err := m.Read(ctx, Request{URL: server.URL + "/seed", Profile: "fixture"}); err != nil {
		t.Fatal(err)
	}
	profile, err := m.Read(ctx, Request{URL: server.URL, Profile: "fixture"})
	if err != nil || !strings.Contains(profile.Text, "Fixture account view") {
		t.Fatalf("profile session lost: %+v %v", profile, err)
	}
	fresh, err := m.Read(ctx, Request{URL: server.URL})
	if err != nil || !strings.Contains(fresh.Text, "Fixture signed out view") {
		t.Fatalf("profile leaked into fresh read: %+v %v", fresh, err)
	}
	t.Log("CHROMIUM_PROFILE_OK fixture_session_retained=true fresh_profile_separate=true")
}

func liveManager(t *testing.T) *Manager {
	t.Helper()
	executable := os.Getenv("BIV_CORE_TEST_CHROMIUM")
	if executable == "" {
		t.Fatal("BIV_CORE_TEST_CHROMIUM must explicitly select the test browser")
	}
	m := New(t.TempDir())
	m.allowLocal = true
	if err := m.Configure(Config{Executable: executable}); err != nil {
		t.Fatal(err)
	}
	return m
}
