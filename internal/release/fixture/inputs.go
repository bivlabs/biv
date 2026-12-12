package fixture

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"debug/buildinfo"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"testing"
	"time"
)

func Write(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

type File struct {
	Name string
	Data []byte
}

func Pack(t *testing.T, files ...File) []byte {
	t.Helper()
	var b bytes.Buffer
	gz, err := gzip.NewWriterLevel(&b, gzip.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(gz)
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Name: f.Name, Typeflag: tar.TypeReg, Mode: 0755, Size: int64(len(f.Data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(f.Data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func Build(t *testing.T, module, name, arch, source string) ([]byte, *debug.BuildInfo) {
	t.Helper()
	tmp := t.TempDir()
	module, err := filepath.Abs(module)
	if err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(tmp, "main.go")
	Write(t, main, []byte(source))
	overlay, err := json.Marshal(map[string]map[string]string{"Replace": {filepath.Join(module, "cmd", name, "main.go"): main}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(tmp, "overlay.json")
	Write(t, path, overlay)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	out := filepath.Join(tmp, name)
	cmd := exec.CommandContext(ctx, filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-trimpath", "-overlay", path, "-o", out, "./cmd/"+name)
	cmd.Dir = module
	cmd.Env = append(os.Environ(), "GOOS=darwin", "GOARCH="+arch, "CGO_ENABLED=0", "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off", "GOTELEMETRY=off", "GOFLAGS=")
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", name, err, msg)
	}
	info, err := buildinfo.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b, info
}

func Programs(t *testing.T, from, builderSource, coreSource string) {
	t.Helper()
	dir := filepath.Join(from, "arm64")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	builder, _ := Build(t, "../..", "biv", "arm64", builderSource)
	core, _ := Build(t, "../../core", "biv-core", "arm64", coreSource)
	for name, b := range map[string][]byte{"biv": builder, "biv-core": core, "biv-computer": builder, "biv-video": builder} {
		Write(t, filepath.Join(dir, name), b)
	}
}
