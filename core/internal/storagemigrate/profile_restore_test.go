package storagemigrate

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/policy"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

type restoreSide struct {
	language string
	consent  []string
	trust    []string
	notes    map[string]string
	typed    bool
	policy   bool
	retract  []string
	signedIn string
	files    map[string]string
	removed  []string
}

const restorePolicyBody = "#!/bin/sh\nexit 0\n"

func restorePolicyDigest() string {
	sum := sha256.Sum256([]byte(restorePolicyBody))
	return hex.EncodeToString(sum[:])
}

const restoreMCP = `{"mcpServers":{"docs":{"command":"run-docs","env":{"DOCS_TOKEN":"typed-1","EMPTY":""}},` +
	`"web":{"url":"https://example.invalid/mcp","headers":{"Authorization":"typed-2"},"bearer_token":"typed-3"}}}`

func restoreEnv(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return tmp
}

func restoreCtx(t *testing.T) context.Context {
	return backupContext(t)
}

func restoreProfile(t *testing.T, side restoreSide) string {
	t.Helper()
	ctx := restoreCtx(t)
	dir := t.TempDir()
	gen := NewGeneration()
	genDir := filepath.Join(dir, "storage", gen)
	storagecheck.OK(t, os.MkdirAll(genDir, 0700))
	for _, d := range []string{dir, filepath.Dir(genDir), genDir} {
		storagecheck.OK(t, os.Chmod(d, 0700))
	}
	db, err := sqlite.Open(ctx, filepath.Join(genDir, backupStateName), sqlite.Options{})
	storagecheck.OK(t, err)
	storagecheck.OK(t, restoreStores(ctx, db))
	storagecheck.OK(t, db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`CREATE TABLE access_route(route TEXT PRIMARY KEY, configured INTEGER NOT NULL)`); err != nil {
			return err
		}
		if side.language != "" {
			if _, err := tx.Exec(`INSERT INTO user_language VALUES (1, ?)`, side.language); err != nil {
				return err
			}
		}
		for _, row := range side.consent {
			f := strings.Split(row, "|")
			if _, err := tx.Exec(`INSERT INTO consent VALUES (?, ?, ?, 1, 2)`, f[0], f[1], f[2]); err != nil {
				return err
			}
		}
		for _, row := range side.trust {
			f := strings.Split(row, "|")
			if _, err := tx.Exec(`INSERT INTO ext_trust_records VALUES (?, ?, ?, ?, ?, 1, 2)`, f[0], f[1], f[2], strings.Repeat("c", 64), f[3]); err != nil {
				return err
			}
		}
		if side.signedIn != "" {
			_, err := tx.Exec(`INSERT INTO access_route VALUES (?, 1)`, side.signedIn)
			return err
		}
		return nil
	}))
	notes, err := memory.OpenSQL(ctx, db)
	storagecheck.OK(t, err)
	for id, content := range side.notes {
		_, err := notes.Apply(ctx, memory.Change{Key: memory.Key{Scope: "user", ID: id}, RequestID: "put_" + id, Content: content}, memory.Origin{Kind: "owner"})
		storagecheck.OK(t, err)
	}
	if side.typed {
		quote := "short reports"
		_, err := notes.Apply(ctx, memory.Change{Key: memory.Key{Scope: "workspace", Workspace: "/w", ID: "preference-replies"},
			RequestID: "typed_1", Content: "Short reports.", Metadata: &memory.Metadata{V: memory.TypedVersion, Type: "preference",
				UID: "m-bbbbbbbbbbbbbbbbbbbb", Project: "p-aaaaaaaaaaaaaaaa", Kind: "explicit", State: "active", Reason: "fixture",
				Sources: []memory.Source{{Workspace: "/w", RunID: "R1", Sequence: 1, SHA256: strings.Repeat("a", 64),
					Quote: quote, Start: 0, End: len([]rune(quote)), Speaker: "owner"}}}}, memory.Origin{Kind: "owner"})
		storagecheck.OK(t, err)
	}
	for _, id := range side.retract {
		_, err := notes.Apply(ctx, memory.Change{Key: memory.Key{Scope: "user", ID: id}, RequestID: "forget_" + id, ExpectedRevision: restoreRevision(t, notes, id), Retract: true}, memory.Origin{Kind: "owner"})
		storagecheck.OK(t, err)
	}
	storagecheck.OK(t, errors.Join(notes.Close(), db.Close()))
	for p, body := range side.files {
		backupWriteFile(t, filepath.Join(dir, filepath.FromSlash(p)), body)
	}
	if side.policy {
		exe := filepath.Join(t.TempDir(), "policy")
		storagecheck.OK(t, os.WriteFile(exe, []byte(restorePolicyBody), 0700))
		registry, err := policy.Open(filepath.Join(dir, "policies"))
		storagecheck.OK(t, err)
		_, err = registry.Install(exe)
		storagecheck.OK(t, err)
	}
	for _, run := range side.removed {
		line, err := json.Marshal(map[string]any{"v": 1, "id": "rm_" + run, "state": "removed", "thread": "t", "runs": []map[string]any{{"id": run}}})
		storagecheck.OK(t, err)
		backupWriteFile(t, filepath.Join(dir, "removed", "conversations.jsonl"), string(line)+"\n")
	}
	storagecheck.OK(t, publish(ctx, dir, Pointer{Format: 1, Generation: gen, ManifestSHA256: strings.Repeat("0", 64)},
		func(context.Context, string) error { return nil }))
	return dir
}

func restoreRevision(t *testing.T, notes *memory.Store, id string) uint64 {
	t.Helper()
	entry, err := notes.Get(memory.Key{Scope: "user", ID: id})
	storagecheck.OK(t, err)
	return entry.Revision
}

func restoreSchemas(t *testing.T) map[string]int {
	t.Helper()
	ctx := restoreCtx(t)
	dir := t.TempDir()
	storagecheck.OK(t, os.Chmod(dir, 0700))
	db, err := sqlite.Open(ctx, filepath.Join(dir, "fresh.sqlite"), sqlite.Options{})
	storagecheck.OK(t, err)
	defer func() { storagecheck.OK(t, db.Close()) }()
	storagecheck.OK(t, restoreStores(ctx, db))
	schemas := map[string]int{}
	storagecheck.OK(t, db.Read(ctx, func(tx *sql.Tx) error {
		sets, err := readRestoreRows(ctx, tx, `SELECT name FROM sqlite_schema WHERE type='table' AND name GLOB 'schema_migrations_*'`)
		for _, row := range sets.rows {
			var v int
			name := row[0].(string)
			err = errors.Join(err, tx.QueryRow(`SELECT max(version) FROM "`+name+`"`).Scan(&v))
			schemas[name] = v
		}
		return err
	}))
	return schemas
}

func restoreArchive(t *testing.T, dir string) string {
	t.Helper()
	ctx := restoreCtx(t)
	p, _, err := ReadPointer(dir)
	storagecheck.OK(t, err)
	db, err := sqlite.Open(ctx, filepath.Join(dir, "storage", p.Generation, backupStateName), sqlite.Options{})
	storagecheck.OK(t, err)
	res, err := ProfileBackup{Dir: dir, Folder: filepath.Join(t.TempDir(), "backups"), Generation: p.Generation, DB: db, Schemas: restoreSchemas(t)}.Run(ctx)
	storagecheck.OK(t, errors.Join(err, db.Close()))
	return res.File
}

func restoreTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	storagecheck.OK(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		sum := sha256.Sum256(body)
		out[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
		return err
	}))
	return out
}

func restoreScratchLeft(t *testing.T, tmp string) {
	t.Helper()
	if left, err := filepath.Glob(filepath.Join(tmp, "biv-storage-verify-*")); err != nil || len(left) != 0 {
		t.Fatalf("scratch left behind: %v %v", left, err)
	}
}

func restoreView(t *testing.T, dir string) map[string]string {
	t.Helper()
	ctx := restoreCtx(t)
	view := map[string]string{}
	for p, sum := range restoreTree(t, dir) {
		if !strings.HasPrefix(p, "storage/") && p != "storage-format" {
			view["file:"+p] = sum
		}
	}
	p, _, err := ReadPointer(dir)
	storagecheck.OK(t, err)
	db, err := sqlite.Open(ctx, filepath.Join(dir, "storage", p.Generation, backupStateName), sqlite.Options{})
	storagecheck.OK(t, err)
	defer func() { storagecheck.OK(t, db.Close()) }()
	storagecheck.OK(t, db.Read(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{`SELECT coalesce((SELECT language FROM user_language), '')`,
			`SELECT coalesce(group_concat(subject || '=' || decision), '') FROM consent`,
			`SELECT coalesce(group_concat(subject_id || '=' || decision), '') FROM ext_trust_records`,
			`SELECT coalesce(group_concat(route), '') FROM access_route`} {
			var v string
			if err := tx.QueryRow(q).Scan(&v); err != nil {
				return err
			}
			view[q] = v
		}
		return nil
	}))
	notes, err := memory.OpenSQL(ctx, db)
	storagecheck.OK(t, err)
	defer func() { storagecheck.OK(t, notes.Close()) }()
	for _, scope := range []memory.Query{{Scope: "user", IncludeRetracted: true}, {Scope: "workspace", Workspace: "/w", IncludeRetracted: true}} {
		snap, err := notes.Search(scope)
		storagecheck.OK(t, err)
		for _, e := range snap.Entries {
			view["memory:"+e.ID] = e.Content + "|" + map[bool]string{true: "forgotten"}[e.Retracted]
		}
	}
	return view
}

func restoreOutcomes(res RestoreResult) map[string]string {
	out := map[string]string{}
	for _, item := range res.Items {
		out[item.Kind+" "+item.Key] = item.Outcome
	}
	return out
}

var restoreSource = restoreSide{language: "en", signedIn: "anthropic", typed: true, policy: true,
	consent: []string{"site|example.com|allow", "app|com.example.Notes|deny"},
	trust:   []string{"hook|user|h1|allowed", "mcp_server|user|m1|declined"},
	notes:   map[string]string{"style": "Short answers.", "tea": "Green tea."},
	files: map[string]string{"runs/r1.jsonl": "{\"a\":1}\n", "runs/r2.jsonl": "{\"b\":1}\n", "runs/r3.jsonl": "{\"c\":1}\n",
		"images/i1.image": "picture", "ext/mcp.json": restoreMCP}}

var restoreTarget = restoreSide{language: "ko", signedIn: "openai",
	notes: map[string]string{"style": "Long answers."}, retract: []string{"style"},
	files:   map[string]string{"runs/r1.jsonl": "{\"a\":1}\n{\"a\":2}\n", "credentials/master.key": "key", "index/index.sqlite": "index"},
	removed: []string{"r2"}}

func TestProfileRestoreKeepsWhatChangedAndBringsBackTheRest(t *testing.T) {
	tmp := restoreEnv(t)
	archive := restoreArchive(t, restoreProfile(t, restoreSource))
	dir := restoreProfile(t, restoreTarget)
	before := restoreTree(t, dir)
	previous, _, err := ReadPointer(dir)
	storagecheck.OK(t, err)
	res, err := ProfileRestore{Dir: dir, Archive: archive, Schemas: restoreSchemas(t)}.Run(restoreCtx(t))
	storagecheck.OK(t, err)
	want := map[string]string{
		"setting user_language":                        RestoreKept,
		"setting consent:site/example.com":             RestoreAsksAgain,
		"setting consent:app/com.example.Notes":        RestoreBroughtBack,
		"setting ext_trust_records:hook/user/h1":       RestoreAsksAgain,
		"setting ext_trust_records:mcp_server/user/m1": RestoreBroughtBack,
		"memory workspace:/w:preference-replies":       RestoreBroughtBack,
		"setting policies/" + restorePolicyDigest():    RestoreBroughtBack,
		"memory user::style":                           RestoreKept,
		"memory user::tea":                             RestoreBroughtBack,
		"conversation runs/r1.jsonl":                   RestoreKept,
		"conversation runs/r2.jsonl":                   RestoreKeptRemoved,
		"conversation runs/r3.jsonl":                   RestoreBroughtBack,
		"history images/i1.image":                      RestoreBroughtBack,
		"setting ext/mcp.json":                         RestoreBroughtBack,
	}
	if got := restoreOutcomes(res); !reflect.DeepEqual(got, want) {
		t.Fatalf("outcomes\n got %v\nwant %v", got, want)
	}
	if res.State != RestoreDone || res.Previous != previous.Generation || res.Generation == "" || res.RetypeSecrets != 4 || !res.SignedIn ||
		res.Counts[restoreKindSkill][RestoreAlreadyHere] != 2 {
		t.Fatalf("result %+v", res)
	}
	for _, item := range res.Items {
		if item.Kind == restoreKindSetting && item.Key == "consent:app/com.example.Notes" && !item.OverFresh {
			t.Fatal("a setting brought back over a fresh value is not named as such")
		}
	}
	after := restoreTree(t, dir)
	for p, sum := range before {
		if p != "storage-format" && after[p] != sum {
			t.Fatalf("%s changed", p)
		}
	}
	view := restoreView(t, dir)
	if view[`SELECT coalesce((SELECT language FROM user_language), '')`] != "ko" ||
		view[`SELECT coalesce(group_concat(subject || '=' || decision), '') FROM consent`] != "com.example.Notes=deny" ||
		view[`SELECT coalesce(group_concat(subject_id || '=' || decision), '') FROM ext_trust_records`] != "m1=declined" ||
		view[`SELECT coalesce(group_concat(route), '') FROM access_route`] != "openai" ||
		view["memory:style"] != "|forgotten" || view["memory:tea"] != "Green tea.|" || view["memory:preference-replies"] != "Short reports.|" {
		t.Fatalf("view %v", view)
	}
	if _, err := os.Stat(filepath.Join(dir, "runs", "r2.jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a removed conversation came back")
	}
	restoreScratchLeft(t, tmp)
}

func TestProfileRestoreSecondRunChangesNothing(t *testing.T) {
	tmp := restoreEnv(t)
	archive := restoreArchive(t, restoreProfile(t, restoreSource))
	dir := restoreProfile(t, restoreTarget)
	job := ProfileRestore{Dir: dir, Archive: archive, Schemas: restoreSchemas(t)}
	_, err := job.Run(restoreCtx(t))
	storagecheck.OK(t, err)
	before := restoreTree(t, dir)
	res, err := job.Run(restoreCtx(t))
	storagecheck.OK(t, err)
	if res.State != RestoreNothing || res.Generation != "" {
		t.Fatalf("second run %+v", res)
	}
	for _, item := range res.Items {
		if item.Outcome == RestoreBroughtBack {
			t.Fatalf("second run brought back %+v", item)
		}
	}
	if after := restoreTree(t, dir); !reflect.DeepEqual(after, before) {
		t.Fatal("the second run changed the profile")
	}
	restoreScratchLeft(t, tmp)
}

var errRestoreHalt = errors.New("halt")

func TestProfileRestoreStoppedHalfwayLeavesWhatWasThere(t *testing.T) {
	tmp := restoreEnv(t)
	archive := restoreArchive(t, restoreProfile(t, restoreSource))
	schemas := restoreSchemas(t)
	whole := restoreProfile(t, restoreTarget)
	_, err := ProfileRestore{Dir: whole, Archive: archive, Schemas: schemas}.Run(restoreCtx(t))
	storagecheck.OK(t, err)
	wantView := restoreView(t, whole)
	halt := func() error { return errRestoreHalt }
	for name, job := range map[string]ProfileRestore{
		"after the stage": {afterStage: halt}, "after the files": {afterFiles: halt}, "before the publish": {beforePublish: halt},
	} {
		t.Run(name, func(t *testing.T) {
			dir := restoreProfile(t, restoreTarget)
			job.Dir, job.Archive, job.Schemas = dir, archive, schemas
			before := restoreTree(t, dir)
			if _, err := job.Run(restoreCtx(t)); !errors.Is(err, errRestoreHalt) {
				t.Fatalf("run: %v", err)
			}
			after := restoreTree(t, dir)
			for p, sum := range before {
				if after[p] != sum {
					t.Fatalf("%s changed before the commit point", p)
				}
			}
			for p := range after {
				if _, had := before[p]; !had && (strings.HasPrefix(p, "storage/") || p == "storage-format") {
					t.Fatalf("%s left behind", p)
				}
			}
			restoreScratchLeft(t, tmp)
			res, err := ProfileRestore{Dir: dir, Archive: archive, Schemas: schemas}.Run(restoreCtx(t))
			storagecheck.OK(t, err)
			if res.RetypeSecrets != 4 {
				t.Fatalf("finishing run asks to type %d secrets again", res.RetypeSecrets)
			}
			if got := restoreView(t, dir); !reflect.DeepEqual(got, wantView) {
				t.Fatalf("finished view\n got %v\nwant %v", got, wantView)
			}
		})
	}
}

func restoreForge(t *testing.T, m ProfileManifest, members []tar.Header, bodies map[string][]byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "forged.tar.gz")
	f, err := os.Create(path)
	storagecheck.OK(t, err)
	zw := gzip.NewWriter(f)
	tw := tar.NewWriter(zw)
	data, err := json.Marshal(m)
	storagecheck.OK(t, err)
	storagecheck.OK(t, tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: backupManifestName, Mode: 0600, Size: int64(len(data))}))
	_, err = tw.Write(data)
	storagecheck.OK(t, err)
	for _, hdr := range members {
		storagecheck.OK(t, tw.WriteHeader(&hdr))
		if hdr.Typeflag == tar.TypeReg {
			_, err = tw.Write(bodies[hdr.Name])
			storagecheck.OK(t, err)
		}
	}
	storagecheck.OK(t, errors.Join(tw.Close(), zw.Close(), f.Close()))
	return path
}

func TestProfileRestoreRefusesAnArchiveItCannotTrust(t *testing.T) {
	tmp := restoreEnv(t)
	archive := restoreArchive(t, restoreProfile(t, restoreSource))
	names, bodies := backupMembers(t, archive)
	var m ProfileManifest
	storagecheck.OK(t, json.Unmarshal(bodies[backupManifestName], &m))
	headers := func(edit func(*tar.Header)) []tar.Header {
		var out []tar.Header
		for _, name := range names[1:] {
			hdr := tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0600, Size: int64(len(bodies[name]))}
			edit(&hdr)
			out = append(out, hdr)
		}
		return out
	}
	same := func(*tar.Header) {}
	entry := func(path string, body []byte) Entry {
		sum := sha256.Sum256(body)
		return Entry{Path: path, Type: "file", Mode: 0600, Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:])}
	}
	cases := map[string]struct {
		archive func() string
		want    error
	}{
		"a changed byte": {func() string {
			changed := map[string][]byte{}
			for k, v := range bodies {
				changed[k] = v
			}
			changed["runs/r1.jsonl"] = []byte("{\"a\":9}\n")
			return restoreForge(t, m, headers(same), changed)
		}, ErrBackupDamaged},
		"a member the format does not know": {func() string {
			extra := m
			extra.Entries = append(append([]Entry{}, m.Entries...), entry("credentials/master.key", []byte("key")))
			b := map[string][]byte{"credentials/master.key": []byte("key")}
			for k, v := range bodies {
				b[k] = v
			}
			return restoreForge(t, extra, append(headers(same), tar.Header{Typeflag: tar.TypeReg, Name: "credentials/master.key", Mode: 0600, Size: 3}), b)
		}, ErrBackupDamaged},
		"a link": {func() string {
			return restoreForge(t, m, headers(func(h *tar.Header) {
				if h.Name == "runs/r1.jsonl" {
					h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, "/etc/hosts", 0
				}
			}), bodies)
		}, ErrBackupDamaged},
		"more bytes than a restore reads": {func() string {
			big := m
			big.Entries = append([]Entry{}, m.Entries...)
			big.Entries[0].Size = maxRestoreBytes + 1
			return restoreForge(t, big, headers(same), bodies)
		}, ErrBackupDamaged},
		"a policy not named by its digest": {func() string {
			body := []byte(restorePolicyBody)
			named := m
			named.Entries = append(append([]Entry{}, m.Entries...), entry("policies/"+strings.Repeat("a", 64), body))
			b := map[string][]byte{"policies/" + strings.Repeat("a", 64): body}
			for k, v := range bodies {
				b[k] = v
			}
			return restoreForge(t, named, append(headers(same), tar.Header{Typeflag: tar.TypeReg, Name: "policies/" + strings.Repeat("a", 64), Mode: 0600, Size: int64(len(body))}), b)
		}, ErrBackupDamaged},
		"a newer store": {func() string {
			newer := m
			newer.Schemas = map[string]int{"schema_migrations_memory": 99}
			return restoreForge(t, newer, headers(same), bodies)
		}, ErrBackupNewer},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := restoreProfile(t, restoreTarget)
			before := restoreTree(t, dir)
			job := ProfileRestore{Dir: dir, Archive: tc.archive(), Schemas: restoreSchemas(t)}
			if _, err := job.Check(); !errors.Is(err, tc.want) {
				t.Fatalf("check: %v", err)
			}
			if _, err := job.Run(restoreCtx(t)); !errors.Is(err, tc.want) {
				t.Fatalf("run: %v", err)
			}
			if after := restoreTree(t, dir); !reflect.DeepEqual(after, before) {
				t.Fatal("a refused archive changed the profile")
			}
			restoreScratchLeft(t, tmp)
		})
	}
}

func TestProfileRestoreMigratesAnOlderBackupInScratchOnly(t *testing.T) {
	tmp := restoreEnv(t)
	ctx := restoreCtx(t)
	source := restoreProfile(t, restoreSide{language: "en"})
	p, _, err := ReadPointer(source)
	storagecheck.OK(t, err)
	db, err := sqlite.Open(ctx, filepath.Join(source, "storage", p.Generation, backupStateName), sqlite.Options{})
	storagecheck.OK(t, err)
	storagecheck.OK(t, db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`DROP TABLE consent; DROP TABLE schema_migrations_consent;
			DROP TABLE ext_plugin_selection; DROP TABLE schema_migrations_ext_plugins;
			DROP TABLE ext_spend_limits; DROP TABLE ext_spend_charges; DROP TABLE schema_migrations_ext_spend;
			DELETE FROM schema_migrations_skills WHERE version = 2`)
		return err
	}))
	schemas := restoreSchemas(t)
	for _, set := range []string{"schema_migrations_consent", "schema_migrations_ext_plugins", "schema_migrations_ext_spend"} {
		delete(schemas, set)
	}
	schemas["schema_migrations_skills"] = 1
	res, err := ProfileBackup{Dir: source, Folder: filepath.Join(t.TempDir(), "backups"), Generation: p.Generation, DB: db, Schemas: schemas}.Run(ctx)
	storagecheck.OK(t, errors.Join(err, db.Close()))
	dir := restoreProfile(t, restoreSide{consent: []string{"site|example.com|deny"}})
	live, _, err := ReadPointer(dir)
	storagecheck.OK(t, err)
	before := restoreTree(t, dir)
	got, err := ProfileRestore{Dir: dir, Archive: res.File, Schemas: restoreSchemas(t)}.Run(ctx)
	storagecheck.OK(t, err)
	if restoreOutcomes(got)["setting user_language"] != RestoreBroughtBack || got.Counts[restoreKindSkill][RestoreAlreadyHere] != 2 {
		t.Fatalf("older backup: %+v", got)
	}
	state := "storage/" + live.Generation + "/" + backupStateName
	if after := restoreTree(t, dir); after[state] != before[state] {
		t.Fatal("the live database was migrated or changed")
	}
	restoreScratchLeft(t, tmp)
}
