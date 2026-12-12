package activation_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/activation"
)

const (
	v1RecordsDir     = "testdata/v1records"
	v1RecordsGolden  = "testdata/v1records/activation.golden.json"
	v1RecordsData    = "/private/tmp/biv-v1records/data"
	v1RecordsConfig  = "/private/tmp/biv-v1records/config"
	v1RecordsRuntime = "runtime.json"
)

var v1RecordsSockets = map[string]string{"client.json": "core.sock", "management.json": "core.sock",
	"rpc-client.json": "core-rpc.sock", "rpc-management.json": "core-rpc.sock"}

type v1RecordsActivation struct {
	Registration activation.Registration `json:"registration"`
	Deliveries   map[string]string       `json:"delivery_token_sha256"`
}

func TestV1RecordsActivationFilesReread(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if os.Getenv("BIV_V1_RECORDS_UPDATE") == "records" {
		v1RecordsWriteRegistration(t)
	}
	first := v1RecordsReadActivation(t, v1RecordsDir)
	got, err := json.MarshalIndent(first, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	if os.Getenv("BIV_V1_RECORDS_UPDATE") != "" {
		if err := os.WriteFile(v1RecordsGolden, got, 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(v1RecordsGolden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("the version-1 activation files read differently from %s", v1RecordsGolden)
	}
	recoded := t.TempDir()
	if err := activation.WriteRegistration(filepath.Join(recoded, v1RecordsRuntime), first.Registration); err != nil {
		t.Fatal(err)
	}
	for name, socket := range v1RecordsSockets {
		token, err := activation.ReadCapability(v1RecordsInstall(t, filepath.Join(v1RecordsDir, name)), filepath.Join(v1RecordsData, socket))
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(map[string]any{"version": 1, "socket": filepath.Join(v1RecordsData, socket), "token": token})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(recoded, name), append(data, '\n'), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if second := v1RecordsReadActivation(t, recoded); !reflect.DeepEqual(first, second) {
		t.Fatalf("the re-encoded activation files read differently:\n%+v\n%+v", first, second)
	}
}

func v1RecordsInstall(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(t.TempDir(), filepath.Base(path))
	if err := os.WriteFile(private, data, 0600); err != nil {
		t.Fatal(err)
	}
	return private
}

func v1RecordsReadActivation(t *testing.T, dir string) v1RecordsActivation {
	t.Helper()
	r, err := activation.ReadRegistration(v1RecordsInstall(t, filepath.Join(dir, v1RecordsRuntime)))
	if err != nil || r == nil {
		t.Fatalf("registration: %+v %v", r, err)
	}
	a := v1RecordsActivation{Registration: *r, Deliveries: map[string]string{}}
	for name, socket := range v1RecordsSockets {
		token, err := activation.ReadCapability(v1RecordsInstall(t, filepath.Join(dir, name)), filepath.Join(v1RecordsData, socket))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		a.Deliveries[name] = fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
	}
	return a
}

func v1RecordsWriteRegistration(t *testing.T) {
	t.Helper()
	expires := time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)
	r := activation.Registration{Version: 1, Executable: "/private/tmp/biv-v1records/bin/biv-core", SHA256: strings.Repeat("a", 64),
		Directory: v1RecordsData, CapabilityFile: filepath.Join(v1RecordsConfig, "client.json"),
		ManagementCapabilityFile:    filepath.Join(v1RecordsConfig, "management.json"),
		RPCCapabilityFile:           filepath.Join(v1RecordsConfig, "rpc-client.json"),
		RPCManagementCapabilityFile: filepath.Join(v1RecordsConfig, "rpc-management.json"),
		ExpiresAt:                   &expires, SkillPack: "/private/tmp/biv-v1records/pack", BivCoreVersion: "1.0.0",
		BivSHA256: strings.Repeat("b", 64)}
	out := filepath.Join(t.TempDir(), v1RecordsRuntime)
	if err := activation.WriteRegistration(out, r); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(v1RecordsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v1RecordsDir, v1RecordsRuntime), data, 0644); err != nil {
		t.Fatal(err)
	}
}
