package images

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func scopedFixture(t *testing.T) (*Store, string, context.Context) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(base, "workspace")
	if err := os.Mkdir(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	store, err := Open(filepath.Join(base, "images"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return store, workspace, ctx
}

func requireOwnership(t *testing.T, ctx context.Context, store *Store, workspace, id string, want bool) {
	t.Helper()
	owned, err := store.Owns(ctx, workspace, id)
	if err != nil || owned != want {
		t.Fatalf("Owns(%q, %q) = %v, %v; want %v", workspace, id, owned, err, want)
	}
}

func TestScopedImagesExactWorkspaceAndReopen(t *testing.T) {
	store, workspace, ctx := scopedFixture(t)
	data := fixture(t, "png")
	ref, err := store.PutScoped(ctx, workspace, "private.png", data)
	if err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{
		filepath.Join(filepath.Dir(workspace), "workspace-sibling"),
		filepath.Join(workspace, "child"),
		filepath.Dir(workspace),
	} {
		if err := os.MkdirAll(other, 0700); err != nil {
			t.Fatal(err)
		}
		requireOwnership(t, ctx, store, other, ref.ID, false)
	}
	reopened, err := Open(store.directory)
	if err != nil {
		t.Fatal(err)
	}
	requireOwnership(t, ctx, reopened, workspace, ref.ID, true)
	retry, err := reopened.PutScoped(ctx, workspace, "renamed.png", data)
	ref.Name = "renamed.png"
	if err != nil || retry != ref {
		t.Fatalf("retry = %+v, %v; want %+v", retry, err, ref)
	}
	if _, got, err := reopened.Get(ctx, ref.ID); err != nil || string(got) != string(data) {
		t.Fatalf("trusted Get changed: %v", err)
	}
}

func TestScopedLegacyObjectsAndGuessedIDsNeverGrantOwnership(t *testing.T) {
	store, workspace, ctx := scopedFixture(t)
	data := fixture(t, "png")
	ref, err := store.Put(ctx, "legacy.png", data)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		requireOwnership(t, ctx, store, workspace, ref.ID, false)
		requireOwnership(t, ctx, store, workspace, strings.Repeat("0", 64), false)
	}
	for _, upload := range [][]byte{[]byte(ref.ID), data[:33], nil} {
		if ref, err := store.PutScoped(ctx, workspace, "guess.png", upload); !errors.Is(err, ErrInvalid) || ref != (Ref{}) {
			t.Fatalf("invalid upload = %+v, %v", ref, err)
		}
	}
	if _, err := store.PutScoped(ctx, workspace, strings.Repeat("a", 256), data); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid name: %v", err)
	}
	requireOwnership(t, ctx, store, workspace, ref.ID, false)
	files, err := os.ReadDir(store.directory)
	if err != nil || len(files) != 1 {
		t.Fatalf("guesses mutated storage: %v, %v", files, err)
	}
	if _, err := store.PutScoped(ctx, workspace, "real-upload.png", data); err != nil {
		t.Fatal(err)
	}
	requireOwnership(t, ctx, store, workspace, ref.ID, true)
}

func TestScopedConcurrentUploadsAcrossStoreHandles(t *testing.T) {
	store, workspace, ctx := scopedFixture(t)
	other := filepath.Join(filepath.Dir(workspace), "other")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	data := fixture(t, "png")
	ref, err := Inspect(data)
	if err != nil {
		t.Fatal(err)
	}
	const count = 32
	start := make(chan struct{})
	results := make(chan error, count)
	for i := range count {
		handle, err := Open(store.directory)
		if err != nil {
			t.Fatal(err)
		}
		scope := workspace
		if i%2 != 0 {
			scope = other
		}
		go func() {
			select {
			case <-start:
			case <-ctx.Done():
				results <- ctx.Err()
				return
			}
			got, err := handle.PutScoped(ctx, scope, "parallel.png", data)
			if err == nil && got.ID != ref.ID {
				err = errors.New("concurrent upload returned a different ID")
			}
			results <- err
		}()
	}
	close(start)
	for range count {
		select {
		case err := <-results:
			if err != nil {
				t.Error(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	reopened, err := Open(store.directory)
	if err != nil {
		t.Fatal(err)
	}
	requireOwnership(t, ctx, reopened, workspace, ref.ID, true)
	requireOwnership(t, ctx, reopened, other, ref.ID, true)
	files, err := os.ReadDir(store.directory)
	if err != nil || len(files) != 3 {
		t.Fatalf("concurrent publication left unexpected files: %v, %v", files, err)
	}
}

func TestScopedWorkspaceAndIDValidation(t *testing.T) {
	store, workspace, ctx := scopedFixture(t)
	data := fixture(t, "png")
	ref, err := Inspect(data)
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(filepath.Dir(workspace), "alias")
	if err := os.Symlink(workspace, alias); err != nil {
		t.Fatal(err)
	}
	ancestorAlias := filepath.Join(filepath.Dir(workspace), "ancestor-alias")
	if err := os.Symlink(filepath.Dir(workspace), ancestorAlias); err != nil {
		t.Fatal(err)
	}
	plainFile := filepath.Join(filepath.Dir(workspace), "file")
	if err := os.WriteFile(plainFile, data, 0600); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(filepath.Dir(workspace), "fifo")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{
		"", ".", "workspace", workspace + "/", workspace + "/../workspace",
		alias, filepath.Join(ancestorAlias, "workspace"), plainFile, fifo,
		filepath.Join(workspace, "missing"), workspace + "\x00", "/" + strings.Repeat("a", maxScopeWorkspace),
	} {
		if got, err := store.PutScoped(ctx, scope, "image.png", data); !errors.Is(err, ErrInvalid) || got != (Ref{}) {
			t.Errorf("PutScoped accepted workspace %q: %+v, %v", scope, got, err)
		}
		if owned, err := store.Owns(ctx, scope, ref.ID); owned || !errors.Is(err, ErrInvalid) {
			t.Errorf("Owns accepted workspace %q: %v, %v", scope, owned, err)
		}
	}
	for _, id := range []string{"", "../outside", strings.ToUpper(ref.ID), ref.ID + "/suffix"} {
		if owned, err := store.Owns(ctx, workspace, id); owned || !errors.Is(err, ErrInvalid) {
			t.Errorf("Owns accepted ID %q: %v, %v", id, owned, err)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.PutScoped(canceled, workspace, "image.png", data); !errors.Is(err, context.Canceled) {
		t.Fatalf("PutScoped ignored cancellation: %v", err)
	}
	if owned, err := store.Owns(canceled, workspace, ref.ID); owned || !errors.Is(err, context.Canceled) {
		t.Fatalf("Owns ignored cancellation: %v, %v", owned, err)
	}
	requireOwnership(t, ctx, store, workspace, ref.ID, false)
}

func TestScopedCorruptClaimsFailClosed(t *testing.T) {
	for _, kind := range []string{"empty", "truncated", "trailing", "version", "workspace", "id", "oversized"} {
		t.Run(kind, func(t *testing.T) {
			store, workspace, ctx := scopedFixture(t)
			data := fixture(t, "png")
			ref, err := store.PutScoped(ctx, workspace, "image.png", data)
			if err != nil {
				t.Fatal(err)
			}
			name, claim := scopeClaim(workspace, ref.ID)
			switch kind {
			case "empty":
				claim = nil
			case "truncated":
				claim = claim[:len(claim)-1]
			case "trailing":
				claim = append(claim, '\n')
			case "version":
				claim[0] = 'X'
			case "workspace":
				_, claim = scopeClaim(workspace+"-other", ref.ID)
			case "id":
				_, claim = scopeClaim(workspace, strings.Repeat("0", 64))
			case "oversized":
				claim = make([]byte, maxScopeWorkspace+1024)
			}
			if err := os.WriteFile(filepath.Join(store.directory, name), claim, 0600); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(store.directory)
			if err != nil {
				t.Fatal(err)
			}
			if owned, err := reopened.Owns(ctx, workspace, ref.ID); owned || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("corrupt claim authorized: %v, %v", owned, err)
			}
			if got, err := reopened.PutScoped(ctx, workspace, "image.png", data); got != (Ref{}) || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("corrupt claim repaired: %+v, %v", got, err)
			}
		})
	}
}

func TestScopedInterruptedPublicationFailsClosed(t *testing.T) {
	store, workspace, ctx := scopedFixture(t)
	data := fixture(t, "png")
	ref, err := store.Put(ctx, "stored-before-claim.png", data)
	if err != nil {
		t.Fatal(err)
	}
	name, claim := scopeClaim(workspace, ref.ID)
	temp := filepath.Join(store.directory, ".scope-interrupted")
	if err := os.WriteFile(temp, claim, 0600); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(store.directory)
	if err != nil {
		t.Fatal(err)
	}
	requireOwnership(t, ctx, reopened, workspace, ref.ID, false)
	if err := os.Rename(temp, filepath.Join(store.directory, name)); err != nil {
		t.Fatal(err)
	}
	imagePath := filepath.Join(store.directory, ref.ID+".image")
	if err := os.Remove(imagePath); err != nil {
		t.Fatal(err)
	}
	if owned, err := reopened.Owns(ctx, workspace, ref.ID); owned || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("claim without object authorized: %v, %v", owned, err)
	}
	for _, invalid := range [][]byte{data[:33], []byte("invalid"), append(append([]byte{}, data...), 0)} {
		if err := os.WriteFile(imagePath, invalid, 0600); err != nil {
			t.Fatal(err)
		}
		if owned, err := reopened.Owns(ctx, workspace, ref.ID); owned || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("claim with corrupt object authorized: %v, %v", owned, err)
		}
		if got, err := reopened.PutScoped(ctx, workspace, "image.png", data); got != (Ref{}) || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("corrupt object repaired: %+v, %v", got, err)
		}
	}
}

func TestScopedUnsafePersistenceEntries(t *testing.T) {
	for _, target := range []string{"image", "claim"} {
		for _, kind := range []string{"symlink", "inside-symlink", "dangling-symlink", "hardlink", "fifo", "directory", "public"} {
			t.Run(target+"/"+kind, func(t *testing.T) {
				store, workspace, ctx := scopedFixture(t)
				data := fixture(t, "png")
				ref, err := store.PutScoped(ctx, workspace, "image.png", data)
				if err != nil {
					t.Fatal(err)
				}
				name, content := scopeClaim(workspace, ref.ID)
				if target == "image" {
					name, content = ref.ID+".image", data
				}
				path := filepath.Join(store.directory, name)
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				outside := filepath.Join(filepath.Dir(workspace), "outside")
				if kind == "inside-symlink" {
					outside = filepath.Join(store.directory, "other")
				}
				if err := os.WriteFile(outside, content, 0600); err != nil {
					t.Fatal(err)
				}
				switch kind {
				case "symlink", "inside-symlink":
					err = os.Symlink(outside, path)
				case "dangling-symlink":
					err = os.Symlink(outside+"-missing", path)
				case "hardlink":
					err = os.Link(outside, path)
				case "fifo":
					err = syscall.Mkfifo(path, 0600)
				case "directory":
					err = os.Mkdir(path, 0700)
				case "public":
					err = os.WriteFile(path, content, 0600)
					if err == nil {
						err = os.Chmod(path, 0644)
					}
				}
				if err != nil {
					t.Fatal(err)
				}
				if owned, err := store.Owns(ctx, workspace, ref.ID); owned || !errors.Is(err, ErrCorrupt) {
					t.Fatalf("unsafe %s authorized: %v, %v", kind, owned, err)
				}
				if got, err := store.PutScoped(ctx, workspace, "image.png", data); got != (Ref{}) || !errors.Is(err, ErrCorrupt) {
					t.Fatalf("unsafe %s accepted: %+v, %v", kind, got, err)
				}
				if got, err := os.ReadFile(outside); err != nil || string(got) != string(content) {
					t.Fatalf("outside file changed: %v", err)
				}
			})
		}
	}
}

func TestScopedStoreDirectoryReplacementFailsClosed(t *testing.T) {
	for _, kind := range []string{"symlink", "public", "file", "fifo"} {
		t.Run(kind, func(t *testing.T) {
			store, workspace, ctx := scopedFixture(t)
			data := fixture(t, "png")
			ref, err := store.PutScoped(ctx, workspace, "image.png", data)
			if err != nil {
				t.Fatal(err)
			}
			original := store.directory + "-original"
			if err := os.Rename(store.directory, original); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "symlink":
				err = os.Symlink(original, store.directory)
			case "public":
				err = os.Mkdir(store.directory, 0700)
				if err == nil {
					err = os.Chmod(store.directory, 0755)
				}
			case "file":
				err = os.WriteFile(store.directory, data, 0600)
			case "fifo":
				err = syscall.Mkfifo(store.directory, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if owned, err := store.Owns(ctx, workspace, ref.ID); owned || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("unsafe store authorized: %v, %v", owned, err)
			}
			if got, err := store.PutScoped(ctx, workspace, "image.png", data); got != (Ref{}) || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("unsafe store accepted upload: %+v, %v", got, err)
			}
		})
	}
}
