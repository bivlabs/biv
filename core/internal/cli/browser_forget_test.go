package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBrowserForgetOneLine(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "browser", "biv")
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	c := command{directory: dir, io: Streams{Out: &output}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := c.browser(ctx, []string{"forget"}); err != nil {
		t.Fatal(err)
	}
	if output.String() != "Biv browser profile cleared.\n" {
		t.Fatalf("output: %q", output.String())
	}
}
