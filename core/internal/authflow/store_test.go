package authflow

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestStoreRejectsSymlinkSpecialAndHardlinkedFiles(t *testing.T) {
	for _, hazard := range []string{"symlink", "hardlink", "fifo", "permissions"} {
		t.Run(hazard, func(t *testing.T) {
			f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
			if err := f.m.Close(); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(f.config.Directory, stateFile)
			storagecheck.Install(t, "logins.json", path)
			switch hazard {
			case "symlink":
				target := filepath.Join(f.root, "target")
				if err := os.Rename(path, target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			case "hardlink":
				if err := os.Link(path, filepath.Join(f.root, "link")); err != nil {
					t.Fatal(err)
				}
			case "fifo":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := syscall.Mkfifo(path, 0600); err != nil {
					t.Fatal(err)
				}
			case "permissions":
				if err := os.Chmod(path, 0644); err != nil {
					t.Fatal(err)
				}
			}
			_, _, err := ReadLegacy(path)
			if !errors.Is(err, ErrUnsafeStore) {
				t.Fatalf("unsafe store error: %v", err)
			}
		})
	}
}

func TestStoreRejectsConcurrentOwnerAndSymlinkDirectory(t *testing.T) {
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
	if m, err := openLogin(t, t.Context(), f.config); !errors.Is(err, ErrStoreInUse) {
		if m != nil {
			m.Close()
		}
		t.Fatalf("second owner accepted: %v", err)
	}
	config := f.config
	config.Directory = filepath.Join(f.root, "alias")
	if err := os.Symlink(f.config.Directory, config.Directory); err != nil {
		t.Fatal(err)
	}
	if m, err := openLogin(t, t.Context(), config); !errors.Is(err, ErrUnsafeStore) {
		if m != nil {
			m.Close()
		}
		t.Fatalf("directory alias accepted: %v", err)
	}
}

func TestStartRejectsStaleRevisionActiveUseAndUnsupportedFlow(t *testing.T) {
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
	receipt, err := f.a.Change(t.Context(), access.ChangeInput{RequestID: "seed", Provider: provider.OpenAI,
		Mode: provider.OAuth, Operation: access.Set, Credential: provider.Credential{Mode: provider.OAuth, AccessToken: "seed"}})
	if err != nil {
		t.Fatal(err)
	}
	_, release, err := f.a.Acquire(t.Context(), provider.OpenAI, provider.OAuth, receipt.Snapshot.BindingID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for _, test := range []struct {
		name     provider.Name
		revision uint64
		want     error
	}{
		{provider.OpenAI, 0, access.ErrRevisionConflict},
		{provider.OpenAI, 1, access.ErrInUse},
		{provider.Anthropic, 0, ErrUnsupported},
		{provider.Name("unknown"), 0, ErrUnsupported},
	} {
		_, err := f.m.Start(t.Context(), "operator", StartRequest{RequestID: "rejected", Provider: test.name, ExpectedAuthRevision: test.revision})
		if !errors.Is(err, test.want) {
			t.Fatalf("admission: got %v want %v", err, test.want)
		}
	}
}
