package runtimes

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

type Python struct {
	Version, SHA256, Member string
	Size                    int64
}

func PinnedPython() (Python, bool) {
	pin, ok := folderPins[platform{"python", runtime.GOOS, runtime.GOARCH}]
	return Python{Version: pin.version, SHA256: pin.digest, Member: pin.member, Size: pin.size}, ok
}

func pythonPlace(dataDir string) (dir, binary, digest string, ok bool) {
	pin, ok := PinnedPython()
	if !ok {
		return "", "", "", false
	}
	dir = filepath.Join(filepath.Clean(dataDir), "runtimes", "python", pin.Version)
	return dir, filepath.Join(dir, filepath.FromSlash(pin.Member)), pin.SHA256, true
}

type PythonLookup struct {
	Folders  []string
	StandIn  string
	Select   string
	Default  string
	Override string
}

var SystemPython = PythonLookup{
	Folders: []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"},
	StandIn: "/usr/bin/python3", Select: "/var/db/xcode_select_link",
	Default: "/Library/Developer/CommandLineTools", Override: "DEVELOPER_DIR",
}

func (l PythonLookup) Find(dataDir string) (state, source string) {
	dir, binary, digest, ok := pythonPlace(dataDir)
	if !ok {
		return "unsupported", ""
	}
	if ok, err := installed(dir, binary, digest); ok && err == nil && validMember(dir, binary) {
		return "ready", "biv"
	}
	if l.system() {
		return "ready", "system"
	}
	return "missing", ""
}

func (l PythonLookup) system() bool {
	for _, folder := range l.Folders {
		candidate := filepath.Join(folder, "python3")
		if runnable(candidate) && (candidate != l.StandIn || runnable(filepath.Join(l.developerFolder(), "usr", "bin", "python3"))) {
			return true
		}
	}
	return false
}

func (l PythonLookup) developerFolder() string {
	if dir := os.Getenv(l.Override); l.Override != "" && dir != "" {
		if info, err := os.Stat(filepath.Join(dir, "Contents", "Developer")); err == nil && info.IsDir() {
			return filepath.Join(dir, "Contents", "Developer")
		}
		return dir
	}
	target, err := os.Readlink(l.Select)
	switch {
	case err != nil:
		return l.Default
	case filepath.IsAbs(target):
		return target
	}
	return filepath.Join(filepath.Dir(l.Select), target)
}

func runnable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0100 != 0
}

func (l PythonLookup) OnSearchPath(path *string, dataDir string) *string {
	if path == nil || *path == "" || !filepath.IsAbs(dataDir) {
		return path
	}
	dir, binary, digest, ok := pythonPlace(dataDir)
	if !ok {
		return path
	}
	if ok, err := installed(dir, binary, digest); !ok || err != nil || l.system() {
		return path
	}
	bin := filepath.Dir(binary)
	folders := filepath.SplitList(*path)
	cleaned := func(want string) func(string) bool {
		return func(folder string) bool { return folder != "" && filepath.Clean(folder) == want }
	}
	if slices.ContainsFunc(folders, cleaned(bin)) {
		return path
	}
	at := slices.IndexFunc(folders, cleaned("/usr/bin"))
	if at < 0 {
		at = len(folders)
	}
	value := strings.Join(slices.Insert(folders, at, bin), string(os.PathListSeparator))
	return &value
}
