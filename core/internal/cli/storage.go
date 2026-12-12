package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/storagemigrate"
	"github.com/bivlabs/biv/core/internal/store/legacyio"
	"golang.org/x/sys/unix"
)

type storageCommand struct {
	command
	after func(string) error
}

func (s storageCommand) boundary(ctx context.Context, step string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.after != nil {
		return s.after(step)
	}
	return nil
}

func (s storageCommand) run(ctx context.Context, args []string) (err error) {
	if len(args) == 0 {
		return errUsage
	}
	fs := flag.NewFlagSet("storage "+args[0], flag.ContinueOnError)
	fs.SetOutput(s.io.Err)
	var dry, check bool
	var backup, into string
	switch args[0] {
	case "migrate":
		fs.BoolVar(&dry, "dry-run", false, "estimate without changing files")
		fs.StringVar(&backup, "backup-dir", "", "empty private backup directory outside the profile")
	case "restore-rehearsal":
		fs.StringVar(&backup, "backup-dir", "", "backup generation directory")
		fs.StringVar(&into, "into", "", "new rehearsal directory")
	case "backup":
		fs.StringVar(&backup, "to", "", "private folder outside the profile for the backup file")
	case "restore":
		fs.StringVar(&backup, "from", "", "backup file that storage backup wrote")
		fs.BoolVar(&check, "check", false, "report whether the restore can run, changing nothing and taking no lock")
	case "status", "verify", "rebuild-index":
	default:
		return errUsage
	}
	if err = fs.Parse(args[1:]); err != nil {
		return err
	}
	if len(fs.Args()) != 0 {
		return errUsage
	}
	if args[0] == "restore-rehearsal" {
		if backup == "" || into == "" {
			return errUsage
		}
		if backup, err = filepath.Abs(backup); err != nil {
			return err
		}
		if into, err = filepath.Abs(into); err != nil {
			return err
		}
		if err = storagemigrate.RestoreFiles(s.directory, backup, into); err == nil {
			err = storagemigrate.BuildStorage(ctx, into, filepath.Join(into, "storage-rehearsal.sqlite"))
		}
		if err != nil {
			return errors.Join(err, s.print(map[string]string{"result": "fail"}))
		}
		return s.print(map[string]string{"result": "pass", "into": into})
	}
	if args[0] == "migrate" && !dry && backup == "" {
		return errors.New("migrate requires --backup-dir or --dry-run")
	}
	info, err := os.Lstat(s.directory)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("require a private data directory")
	}
	if args[0] == "backup" {
		return s.backup(ctx, backup)
	}
	if args[0] == "restore" {
		if backup == "" {
			return errUsage
		}
		if backup, err = filepath.Abs(backup); err != nil {
			return err
		}
		return storageRestore(ctx, newRestoreRun(s, backup), check)
	}
	readOnly := dry || args[0] == "status" || args[0] == "verify"
	release, err := storageLocks(ctx, s.directory, readOnly)
	if err != nil {
		return err
	}
	if args[0] == "status" {
		if err := release(); err != nil {
			return err
		}
		return s.status()
	}
	defer func() { err = errors.Join(err, release()) }()
	switch args[0] {
	case "migrate":
		return s.migrate(ctx, backup, dry)
	case "verify":
		return s.verify(ctx)
	default:
		return s.rebuildIndex()
	}
}

type layout struct {
	Stages   []string `json:"stages"`
	Inactive []string `json:"inactive_generations"`
}

func storageLayout(dir, active string) (layout, error) {
	l := layout{[]string{}, []string{}}
	d, err := legacyio.OpenDir(filepath.Join(dir, "storage"), nil)
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return l, err
	}
	defer d.Close()
	es, err := d.ReadDir(-1)
	if err != nil {
		return l, err
	}
	for _, e := range es {
		n := e.Name()
		if strings.HasPrefix(n, ".stage-") {
			if !storagemigrate.ValidGeneration(strings.TrimPrefix(n, ".stage-")) || !e.IsDir() {
				return l, fmt.Errorf("unsafe stage: %s", n)
			}
			l.Stages = append(l.Stages, n)
		} else if storagemigrate.ValidGeneration(n) && n != active {
			l.Inactive = append(l.Inactive, n)
		}
	}
	slices.Sort(l.Stages)
	slices.Sort(l.Inactive)
	return l, nil
}

func (s storageCommand) status() error {
	p, active, err := storagemigrate.ReadPointer(s.directory)
	if err != nil {
		return err
	}
	l, err := storageLayout(s.directory, p.Generation)
	if err != nil {
		return err
	}
	sources, err := storagemigrate.Presence(s.directory)
	if err != nil {
		return err
	}
	var pointer *storagemigrate.Pointer
	if active {
		pointer = &p
	}
	return s.print(struct {
		layout
		Pointer *storagemigrate.Pointer `json:"pointer"`
		Active  string                  `json:"active_generation"`
		Sources map[string]bool         `json:"legacy_sources"`
	}{l, pointer, p.Generation, sources})
}

func problems(ps []storagemigrate.Problem, warnings bool) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		msg := "invalid or unreadable legacy source"
		if warnings {
			msg = p.Err.Error()
		}
		out = append(out, p.Source+": "+msg)
	}
	return out
}

func freeBytes(path string) (int64, error) {
	var st unix.Statfs_t
	err := unix.Statfs(path, &st)
	return int64(st.Bavail) * int64(st.Bsize), err
}

func (s storageCommand) dryRun(backup string, r storagemigrate.Report, planErr error) error {
	type counts struct {
		Name    string         `json:"name"`
		Missing bool           `json:"missing"`
		Counts  map[string]int `json:"counts"`
		Bytes   int64          `json:"bytes"`
	}
	var sources []counts
	for _, src := range r.Sources {
		var n int64
		for _, f := range src.Files {
			n += f.Size
		}
		sources = append(sources, counts{src.Name, src.Missing, src.Counts, n})
	}
	free, err := freeBytes(s.directory)
	if err != nil {
		return err
	}
	space := map[string]int64{"data_free_bytes": free, "state_estimated_bytes": 1024*1024 + 3*r.TotalBytes}
	block := problems(r.Blocking, false)
	if planErr == nil {
		m, e := storagemigrate.Inventory(s.directory, r)
		if e != nil {
			planErr = e
			block = append(block, e.Error())
		} else {
			space["backup_estimated_bytes"] = m.Bytes() + int64(len(m.Entries)+1)*4096
			space["total_estimated_bytes"] = space["state_estimated_bytes"] + space["backup_estimated_bytes"]
		}
	}
	if backup != "" {
		p, e := storagemigrate.BackupDir(s.directory, backup)
		if e != nil {
			return e
		}
		if _, e = os.Stat(p); errors.Is(e, os.ErrNotExist) {
			p = filepath.Dir(p)
		}
		space["backup_free_bytes"], err = freeBytes(p)
		if err != nil {
			return err
		}
	}
	_, active, e := storagemigrate.ReadPointer(s.directory)
	if e != nil {
		return e
	}
	if active {
		block = append(block, "storage-format already present")
	}
	err = s.print(map[string]any{"sources": sources, "legacy_bytes": r.TotalBytes, "warnings": problems(r.Warnings, true), "blocking": block, "space": space})
	if len(block) != 0 || planErr != nil {
		return errors.Join(err, errors.New("migration blocked"))
	}
	return err
}

func (s storageCommand) migrate(ctx context.Context, backup string, dry bool) error {
	r, err := storagemigrate.Plan(s.directory)
	if dry {
		return s.dryRun(backup, r, err)
	}
	if err != nil {
		return fmt.Errorf("migration blocked: %s", strings.Join(problems(r.Blocking, false), "; "))
	}
	if _, present, err := storagemigrate.ReadPointer(s.directory); err != nil {
		return err
	} else if present {
		return errors.New("storage-format already present")
	}
	if _, err = storagemigrate.BackupDir(s.directory, backup); err != nil {
		return err
	}
	root := filepath.Join(s.directory, "storage")
	l, err := storageLayout(s.directory, "")
	if err != nil {
		return err
	}
	for _, n := range l.Stages {
		if err = os.RemoveAll(filepath.Join(root, n)); err != nil {
			return err
		}
	}
	if err = s.boundary(ctx, "a"); err != nil {
		return err
	}
	gen := storagemigrate.NewGeneration()
	m, hash, err := storagemigrate.Backup(s.directory, backup, gen, r)
	if err != nil {
		return err
	}
	if err = s.boundary(ctx, "b"); err != nil {
		return err
	}
	if err := storagemigrate.Install(ctx, s.directory, storagemigrate.Pointer{Format: 1, Generation: gen, ManifestSHA256: hash}, m, s.boundary); err != nil {
		return err
	}
	return s.print(map[string]any{"generation": gen, "backup": filepath.Join(backup, gen), "manifest_sha256": hash, "entries": len(m.Entries), "bytes": m.Bytes()})
}

func (s storageCommand) rebuildIndex() error {
	dir := filepath.Join(s.directory, "index")
	d, err := legacyio.OpenDir(dir, nil)
	moved := []string{}
	if err == nil {
		defer d.Close()
		path := filepath.Join(dir, "index.sqlite")
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			st, e := os.Lstat(path + suffix)
			if errors.Is(e, os.ErrNotExist) {
				continue
			}
			if e != nil {
				return e
			}
			if !st.Mode().IsRegular() {
				return fmt.Errorf("%s: not a regular index file", path+suffix)
			}
		}
		_, moved, err = moveIndex(path, false)
		if err == nil && len(moved) != 0 {
			err = storagemigrate.SyncDir(dir)
		}
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return s.print(map[string]any{"moved": moved})
}
