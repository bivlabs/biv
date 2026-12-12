package evidence

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCaptureBindsDirectoryIdentitySeparatelyFromEqualFileState(t *testing.T) {
	for _, replacement := range []bool{false, true} {
		name := "same directory"
		if replacement {
			name = "replacement with identical files"
		}
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			workspace := filepath.Join(parent, "workspace")
			create := func() {
				t.Helper()
				if err := os.Mkdir(workspace, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(workspace, "note.txt"), []byte("retained text\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			create()
			writer, err := os.OpenRoot(workspace)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := writer.Close(); err != nil {
					t.Error(err)
				}
			}()
			writerIdentity, err := writer.Stat(".")
			if err != nil {
				t.Fatal(err)
			}
			scope := Scope{Paths: []string{"note.txt"}}
			before, identity, err := CaptureBound(t.Context(), workspace, scope, "")
			if err != nil || !before.Complete {
				t.Fatalf("initial observation: %+v %v", before, err)
			}

			if replacement {
				if err := os.Rename(workspace, filepath.Join(parent, "retained")); err != nil {
					t.Fatal(err)
				}
				create()
			}
			after, current, err := CaptureBound(t.Context(), workspace, scope, "")

			if err != nil || !after.Complete || before.SHA256 != after.SHA256 ||
				identity.Same(current) == replacement || current.Matches(writerIdentity) == replacement || (RootIdentity{}).Same(current) ||
				len(after.Entries) != 1 || len(after.Entries[0].Content) != 0 {
				t.Fatalf("root binding confused identity and bytes: same=%v before=%+v after=%+v error=%v",
					identity.Same(current), before, after, err)
			}
		})
	}
}
