package browser

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type appOrigin struct{ upstream, local string }

func previewOrigin(q OpenRequest, upstream string) appOrigin {
	if !q.Visible || !q.Dev || !(q.Loop || q.devPreview) || !strings.HasPrefix(upstream, "http://") {
		return appOrigin{}
	}
	u, err := url.Parse(upstream)
	if err != nil {
		return appOrigin{}
	}
	id := sha256.Sum256([]byte(q.Workspace + "\x00" + upstream))
	return appOrigin{upstream, fmt.Sprintf("http://biv-%x.localhost:%s", id[:16], u.Port())}
}

func replaceOrigin(raw, from, to string) string {
	if from == "" {
		return raw
	}
	rest, ok := strings.CutPrefix(raw, from)
	if !ok || (rest != "" && !strings.ContainsRune("/?#", rune(rest[0]))) {
		return raw
	}
	return to + rest
}

func (a appOrigin) address(raw string) string { return replaceOrigin(raw, a.upstream, a.local) }
func (a appOrigin) source(raw string) string  { return replaceOrigin(raw, a.local, a.upstream) }

func stateLocator(dir string, create bool) (string, error) {
	path := filepath.Join(dir, ".result-state")
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) && create {
		id := rand.Text()
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return "", err
		}
		_, err = file.WriteString(id)
		if err = errors.Join(err, file.Close()); err != nil {
			return "", err
		}
		return id, nil
	}
	if err != nil {
		return "", ErrPreviewState
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() < 26 || st.Size() > 256 {
		return "", ErrPreviewState
	}
	data, err := io.ReadAll(io.LimitReader(file, 257))
	if err != nil || int64(len(data)) != st.Size() {
		return "", ErrPreviewState
	}
	return string(data), nil
}
