package credentials

import (
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

type probeFile struct {
	size, modified int64
	mode           os.FileMode
}

func probeFiles(t *testing.T, dir string) map[string]probeFile {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string]probeFile)
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name()] = probeFile{info.Size(), info.ModTime().UnixNano(), info.Mode()}
	}
	return files
}

func TestProbeReadsOnlyTheSelectedRecordWithoutMigration(t *testing.T) {
	for _, tc := range []struct {
		name string
		want ProbeState
	}{
		{"absent", ProbeAbsent}, {"usable", ProbeUsable}, {"legacy", ProbeMigrationPending},
		{"permissions", ProbeUnavailable}, {"key-permissions", ProbeUnavailable},
		{"wrong-key", ProbeUnreadable}, {"bad-envelope", ProbeUnreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, native, original := savedVault(t)
			if err := v.Save(t.Context(), provider.Anthropic, sampleCredential(provider.APIKey)); err != nil {
				t.Fatal(err)
			}
			file, err := recordName(provider.OpenAI, provider.OAuth)
			if err != nil {
				t.Fatal(err)
			}
			record, key := filepath.Join(v.dir, file), filepath.Join(v.dir, keyFileName)
			if err := os.Remove(filepath.Join(v.dir, ".lock")); err != nil {
				t.Fatal(err)
			}
			switch tc.name {
			case "absent":
				err = os.Remove(record)
			case "legacy":
				err = os.Remove(key)
			case "permissions":
				err = os.Chmod(record, 0644)
			case "key-permissions":
				err = os.Chmod(key, 0644)
			case "wrong-key":
				err = os.WriteFile(key, append([]byte(keyFileHeader), make([]byte, 32)...), 0600)
			case "bad-envelope":
				err = os.WriteFile(record, []byte{0}, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			before := probeFiles(t, v.dir)
			got := v.Probe(t.Context(), provider.OpenAI, provider.OAuth)
			if got.State != tc.want || native.calls != 0 || !maps.Equal(before, probeFiles(t, v.dir)) {
				t.Fatalf("state=%s want=%s native calls=%d", got.State, tc.want, native.calls)
			}
			if tc.want == ProbeUsable && !got.ExpiresAt.Equal(original.ExpiresAt) {
				t.Fatal("missing selected record expiry")
			}
		})
	}
}
