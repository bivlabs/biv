package runtimes

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

type pythonEntry struct {
	name string
	kind byte
	body string
	mode int64
}

const pythonMember = "python/bin/python3.13"

const pythonRuns = "#!/bin/sh\nexit 0\n"

var pythonGood = []pythonEntry{
	{"python/", tar.TypeDir, "", 0755},
	{"python/bin/", tar.TypeDir, "", 0755},
	{pythonMember, tar.TypeReg, pythonRuns, 0755},
	{"python/bin/python3", tar.TypeSymlink, "python3.13", 0777},
	{"python/lib/os.py", tar.TypeReg, "library", 0644},
	{"python/lib/tools", tar.TypeSymlink, "../bin", 0777},
}

func pythonArchive(t *testing.T, entries ...pythonEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: e.mode, Typeflag: e.kind}
		switch e.kind {
		case tar.TypeReg:
			h.Size = int64(len(e.body))
		case tar.TypeSymlink, tar.TypeLink:
			h.Linkname = e.body
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func pythonManager(t *testing.T, data []byte, archiveDigest, memberDigest string) (*Manager, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	s := server(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Write(data)
	})
	if archiveDigest == "" {
		archiveDigest = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	if memberDigest == "" {
		memberDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(pythonRuns)))
	}
	m, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m.client = s.Client()
	pin := folderRelease{release{"test-version", s.URL + "/python.tar.gz", archiveDigest, pythonMember}, memberDigest, int64(len(data)), pythonFirstRun}
	m.releases = map[string]release{"python": pin.release}
	m.folders = map[string]folderRelease{"python": pin}
	m.gates = map[string]chan struct{}{"python": make(chan struct{}, 1)}
	return m, &requests
}

func TestPythonFolderInstallsWholeOnce(t *testing.T) {
	m, requests := pythonManager(t, pythonArchive(t, pythonGood...), "", "")
	path, notice, err := m.Repair(bounded(t), "python")
	dir := filepath.Join(m.dataDir, "runtimes", "python", "test-version")
	if err != nil || path != filepath.Join(dir, "python", "bin", "python3.13") || notice == nil || *notice != (Download{"python", "test-version"}) {
		t.Fatalf("install: %q, %v, %v", path, notice, err)
	}
	for name, want := range map[string]string{"python/bin/python3": pythonRuns, "python/lib/os.py": "library", "python/lib/tools/python3.13": pythonRuns} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(b) != want {
			t.Fatalf("%s: %q, %v", name, b, err)
		}
	}
	for name, want := range map[string]os.FileMode{"python/bin/python3.13": 0700, "python/lib/os.py": 0600} {
		if info, err := os.Lstat(filepath.Join(dir, name)); err != nil || info.Mode().Perm() != want {
			t.Fatalf("%s mode: %v, %v", name, info, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, ".member")); err != nil || string(b) != fmt.Sprintf("%x", sha256.Sum256([]byte(pythonRuns))) {
		t.Fatalf("member marker: %q, %v", b, err)
	}
	again, notice, err := m.Repair(bounded(t), "python")
	if err != nil || again != path || notice != nil || requests.Load() != 1 {
		t.Fatalf("second run: %q, %v, %v, %d requests", again, notice, err, requests.Load())
	}
}

func TestPythonFolderRefusesAMismatchBeforeOrAfterUnpacking(t *testing.T) {
	data := pythonArchive(t, pythonGood...)
	for name, digests := range map[string][2]string{
		"archive": {strings.Repeat("0", 64), ""},
		"member":  {"", strings.Repeat("0", 64)},
	} {
		t.Run(name, func(t *testing.T) {
			m, requests := pythonManager(t, data, digests[0], digests[1])
			if path, notice, err := m.Repair(bounded(t), "python"); err == nil || path != "" || notice != nil {
				t.Fatalf("accepted a mismatched %s: %q, %v, %v", name, path, notice, err)
			}
			if requests.Load() != 1 {
				t.Fatalf("%d requests", requests.Load())
			}
			assertEmpty(t, m, "python")
		})
	}
}

func TestPythonFolderRefusesWhatItCannotTrust(t *testing.T) {
	for _, tc := range []struct {
		name    string
		extra   []pythonEntry
		entries int
		bytes   int64
	}{
		{name: "absolute name", extra: []pythonEntry{{"/python/x", tar.TypeReg, "x", 0644}}},
		{name: "climbing name", extra: []pythonEntry{{"python/../x", tar.TypeReg, "x", 0644}}},
		{name: "outside the folder", extra: []pythonEntry{{"other/x", tar.TypeReg, "x", 0644}}},
		{name: "link leaves", extra: []pythonEntry{{"python/l", tar.TypeSymlink, "../../x", 0777}}},
		{name: "absolute link", extra: []pythonEntry{{"python/l", tar.TypeSymlink, "/tmp", 0777}}},
		{name: "link chain leaves", extra: []pythonEntry{{"python/bin/up", tar.TypeSymlink, "..", 0777}, {"python/f", tar.TypeSymlink, "bin/up/..", 0777}}},
		{name: "written through a link", extra: []pythonEntry{{"python/l", tar.TypeSymlink, "bin", 0777}, {"python/l/x", tar.TypeReg, "x", 0644}}},
		{name: "hard link", extra: []pythonEntry{{"python/h", tar.TypeLink, pythonMember, 0644}}},
		{name: "device", extra: []pythonEntry{{"python/d", tar.TypeChar, "", 0644}}},
		{name: "pipe", extra: []pythonEntry{{"python/p", tar.TypeFifo, "", 0644}}},
		{name: "duplicate", extra: []pythonEntry{{pythonMember, tar.TypeReg, "member bytes", 0755}}},
		{name: "too many entries", entries: len(pythonGood) - 1},
		{name: "too many bytes", bytes: 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := pythonManager(t, pythonArchive(t, append(pythonGood[:len(pythonGood):len(pythonGood)], tc.extra...)...), "", "")
			if tc.entries > 0 {
				m.folderEntries = tc.entries
			}
			if tc.bytes > 0 {
				m.folderBytes = tc.bytes
			}
			if path, notice, err := m.Repair(bounded(t), "python"); err == nil || path != "" || notice != nil {
				t.Fatalf("accepted: %q, %v, %v", path, notice, err)
			}
			assertEmpty(t, m, "python")
			if entries, err := os.ReadDir(filepath.Join(m.dataDir, "runtimes")); err != nil || len(entries) != 1 {
				t.Fatalf("wrote beside the folder: %v, %v", entries, err)
			}
		})
	}
}

func pythonInstalled(t *testing.T, dataDir, member string) string {
	t.Helper()
	pin, ok := PinnedPython()
	if !ok {
		t.Skip("no Python is pinned for this computer")
	}
	dir := filepath.Join(dataDir, "runtimes", "python", pin.Version)
	binary := filepath.Join(dir, filepath.FromSlash(pin.Member))
	if err := os.MkdirAll(filepath.Dir(binary), 0700); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{binary: member, filepath.Join(dir, ".complete"): pin.SHA256,
		filepath.Join(dir, ".member"): fmt.Sprintf("%x", sha256.Sum256([]byte(member)))} {
		if err := os.WriteFile(path, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Dir(binary)
}

func pythonScript(t *testing.T, path, marker string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\ntouch '"+filepath.Join(marker, "ran")+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestPythonLookupDecidesFromFilesAlone(t *testing.T) {
	if _, ok := PinnedPython(); !ok {
		t.Skip("no Python is pinned for this computer")
	}
	marker := t.TempDir()
	for _, tc := range []struct {
		name                        string
		standIn, selected, fallback bool
		link, own, biv, damaged     bool
		state, source               string
	}{
		{name: "nothing", state: "missing"},
		{name: "stand-in without the developer tools", standIn: true, state: "missing"},
		{name: "stand-in with the default developer tools", standIn: true, fallback: true, state: "ready", source: "system"},
		{name: "stand-in with the selected developer tools", standIn: true, link: true, selected: true, state: "ready", source: "system"},
		{name: "selection without python3 wins over the default", standIn: true, link: true, fallback: true, state: "missing"},
		{name: "a real python3 of the person's own", own: true, state: "ready", source: "system"},
		{name: "Biv's own copy", biv: true, state: "ready", source: "biv"},
		{name: "Biv's damaged copy", biv: true, damaged: true, state: "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, data := t.TempDir(), t.TempDir()
			l := PythonLookup{Folders: []string{filepath.Join(root, "usr-bin"), filepath.Join(root, "bin")},
				StandIn: filepath.Join(root, "usr-bin", "python3"), Select: filepath.Join(root, "select"), Default: filepath.Join(root, "default")}
			if tc.standIn {
				pythonScript(t, l.StandIn, marker)
			}
			if tc.fallback {
				pythonScript(t, filepath.Join(l.Default, "usr", "bin", "python3"), marker)
			}
			if tc.link {
				selected := filepath.Join(root, "selected")
				if err := os.MkdirAll(selected, 0700); err != nil {
					t.Fatal(err)
				}
				if tc.selected {
					pythonScript(t, filepath.Join(selected, "usr", "bin", "python3"), marker)
				}
				if err := os.Symlink(selected, l.Select); err != nil {
					t.Fatal(err)
				}
			}
			if tc.own {
				pythonScript(t, filepath.Join(root, "bin", "python3"), marker)
			}
			if tc.biv {
				bin := pythonInstalled(t, data, "#!/bin/sh\ntouch '"+filepath.Join(marker, "ran")+"'\n")
				if tc.damaged {
					pin, _ := PinnedPython()
					if err := os.WriteFile(filepath.Join(bin, filepath.Base(pin.Member)), []byte("changed"), 0700); err != nil {
						t.Fatal(err)
					}
				}
			}
			if state, source := l.Find(data); state != tc.state || source != tc.source {
				t.Fatalf("got %s/%s, want %s/%s", state, source, tc.state, tc.source)
			}
		})
	}
	if _, err := os.Lstat(filepath.Join(marker, "ran")); !os.IsNotExist(err) {
		t.Fatalf("a python3 was run: %v", err)
	}
}

func TestOnSearchPathPutsBivsPythonJustBeforeTheSystemFolder(t *testing.T) {
	none := PythonLookup{Folders: []string{t.TempDir()}}
	empty := t.TempDir()
	path := "/own/bin:/usr/bin:/bin"
	if got := none.OnSearchPath(&path, empty); got != &path {
		t.Fatalf("changed without an installation: %v", *got)
	}
	data := t.TempDir()
	bin := pythonInstalled(t, data, "member")
	for _, tc := range []struct{ path, want string }{
		{"/own/bin:/usr/bin:/bin", "/own/bin:" + bin + ":/usr/bin:/bin"},
		{"/own/bin:/usr/bin/:/bin", "/own/bin:" + bin + ":/usr/bin/:/bin"},
		{"/own/bin::/usr//bin", "/own/bin::" + bin + ":/usr//bin"},
		{"/own/bin", "/own/bin:" + bin},
		{bin + ":/usr/bin", bin + ":/usr/bin"},
		{bin + "/:/usr/bin", bin + "/:/usr/bin"},
	} {
		path := tc.path
		if got := none.OnSearchPath(&path, data); got == nil || *got != tc.want {
			t.Fatalf("%q: got %v, want %q", tc.path, got, tc.want)
		}
	}
	explicitEmpty := ""
	if got := none.OnSearchPath(&explicitEmpty, data); got != &explicitEmpty || none.OnSearchPath(nil, data) != nil {
		t.Fatal("an empty or absent path changed")
	}
	if got := none.OnSearchPath(&path, "relative"); got != &path {
		t.Fatal("a relative data folder was used")
	}
}

func TestOnSearchPathLeavesThePathAloneBesideASystemPython(t *testing.T) {
	marker, data := t.TempDir(), t.TempDir()
	pythonInstalled(t, data, "member")
	root := t.TempDir()
	own := PythonLookup{Folders: []string{filepath.Join(root, "bin")}}
	pythonScript(t, filepath.Join(root, "bin", "python3"), marker)
	standIn := PythonLookup{Folders: []string{filepath.Join(root, "usr-bin")}, StandIn: filepath.Join(root, "usr-bin", "python3"),
		Select: filepath.Join(root, "absent-link"), Default: filepath.Join(root, "tools")}
	pythonScript(t, standIn.StandIn, marker)
	pythonScript(t, filepath.Join(standIn.Default, "usr", "bin", "python3"), marker)
	for name, l := range map[string]PythonLookup{"own": own, "stand-in with the developer tools": standIn} {
		path := "/own/bin:/usr/bin:/bin"
		if got := l.OnSearchPath(&path, data); got != &path {
			t.Fatalf("%s: the path changed to %q", name, *got)
		}
	}
	bare := standIn
	bare.Default = filepath.Join(root, "no-tools")
	path := "/usr/bin"
	if got := bare.OnSearchPath(&path, data); got == &path {
		t.Fatal("the stand-in alone kept Biv's Python off the path")
	}
	if _, err := os.Lstat(filepath.Join(marker, "ran")); !os.IsNotExist(err) {
		t.Fatalf("a python3 was run: %v", err)
	}
}

func TestPythonLookupHonoursTheDeveloperFolderVariable(t *testing.T) {
	if _, ok := PinnedPython(); !ok {
		t.Skip("no Python is pinned for this computer")
	}
	marker, root, data := t.TempDir(), t.TempDir(), t.TempDir()
	selected, without, bundle := filepath.Join(root, "selected"), filepath.Join(root, "without"), filepath.Join(root, "Tools.app")
	pythonScript(t, filepath.Join(selected, "usr", "bin", "python3"), marker)
	pythonScript(t, filepath.Join(bundle, "Contents", "Developer", "usr", "bin", "python3"), marker)
	if err := os.MkdirAll(without, 0700); err != nil {
		t.Fatal(err)
	}
	l := PythonLookup{Folders: []string{filepath.Join(root, "usr-bin")}, StandIn: filepath.Join(root, "usr-bin", "python3"),
		Select: filepath.Join(root, "select"), Default: filepath.Join(root, "default"), Override: "BIV_TEST_PYTHON_DEVELOPER_DIR"}
	pythonScript(t, l.StandIn, marker)
	if err := os.Symlink(selected, l.Select); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, value, state string }{
		{"unset: the selection", "", "ready"},
		{"a folder without python3 wins over the selection", without, "missing"},
		{"an app bundle", bundle, "ready"},
		{"a folder with python3", filepath.Join(bundle, "Contents", "Developer"), "ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(l.Override, tc.value)
			if state, _ := l.Find(data); state != tc.state {
				t.Fatalf("got %s, want %s", state, tc.state)
			}
		})
	}
	if _, err := os.Lstat(filepath.Join(marker, "ran")); !os.IsNotExist(err) {
		t.Fatalf("a python3 was run: %v", err)
	}
}

func TestPythonFolderIsRunOnceBeforeItIsPublished(t *testing.T) {
	record := t.TempDir()
	t.Setenv("BIV_TEST_PYTHON_LEAK", "leaked")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + filepath.Join(record, "args") + "'\nenv > '" + filepath.Join(record, "env") + "'\n"
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"runs", script + "exit 0\n", true},
		{"fails", script + "echo 'cannot load' >&2\nexit 1\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entries := append([]pythonEntry(nil), pythonGood...)
			entries[2].body = tc.body
			m, _ := pythonManager(t, pythonArchive(t, entries...), "", fmt.Sprintf("%x", sha256.Sum256([]byte(tc.body))))
			path, notice, err := m.Repair(bounded(t), "python")
			if tc.ok != (err == nil) || tc.ok != (path != "") || tc.ok != (notice != nil) {
				t.Fatalf("install: %q, %v, %v", path, notice, err)
			}
			if !tc.ok {
				assertEmpty(t, m, "python")
			}
			args, err := os.ReadFile(filepath.Join(record, "args"))
			if err != nil || string(args) != strings.Join(pythonFirstRun, "\n")+"\n" {
				t.Fatalf("run with %q, %v", args, err)
			}
			env, err := os.ReadFile(filepath.Join(record, "env"))
			if err != nil || !strings.Contains(string(env), "PATH=/usr/bin:/bin\n") ||
				strings.Contains(string(env), "BIV_TEST_PYTHON_LEAK") || strings.Contains(string(env), "HOME=") {
				t.Fatalf("run with environment %q, %v", env, err)
			}
		})
	}
}
