package browser

import (
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type previewPages struct {
	mu      sync.Mutex
	origins map[string]*pageOrigin
}

func (s *previewPages) open(workspace, file string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.origins == nil {
		s.origins = make(map[string]*pageOrigin)
	}
	origin := s.origins[workspace]
	if origin == nil {
		origin = new(pageOrigin)
		s.origins[workspace] = origin
	}
	return origin.open(file)
}

func (s *previewPages) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	for _, origin := range s.origins {
		err = errors.Join(err, origin.close())
	}
	s.origins = nil
	return err
}

type pageOrigin struct {
	mu            sync.Mutex
	server        *http.Server
	host          string
	rootByToken   map[string]*os.Root
	tokenByFolder map[string]string
}

func (s *pageOrigin) open(file string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server == nil {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", err
		}
		s.server = &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
		s.host, s.rootByToken, s.tokenByFolder = ln.Addr().String(), map[string]*os.Root{}, map[string]string{}
		go s.server.Serve(ln)
	}
	dir := filepath.Dir(file)
	token, ok := s.tokenByFolder[dir]
	if !ok {
		root, err := os.OpenRoot(dir)
		if err != nil {
			return "", err
		}
		token = rand.Text()
		s.rootByToken[token], s.tokenByFolder[dir] = root, token
	}
	return "http://" + s.host + "/" + token + "/" + url.PathEscape(filepath.Base(file)), nil
}

func (s *pageOrigin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "read only", http.StatusMethodNotAllowed)
		return
	}
	token, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	s.mu.Lock()
	root, host := s.rootByToken[token], s.host
	s.mu.Unlock()
	name := strings.TrimPrefix(path.Clean("/"+rest), "/")
	if root == nil || !pageHost(r.Host, host) || !servable(name) {
		http.NotFound(w, r)
		return
	}
	f, err := root.Open(filepath.FromSlash(name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 != 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, info.ModTime(), f)
}

func servable(name string) bool {
	if name == "" || name == "." {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(strings.ToLower(part), ".app") {
			return false
		}
	}
	return true
}

func pageHost(got, host string) bool {
	_, port, err := net.SplitHostPort(host)
	return err == nil && (got == host || got == net.JoinHostPort("localhost", port))
}

func (s *pageOrigin) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server == nil {
		return nil
	}
	err := s.server.Close()
	for _, root := range s.rootByToken {
		err = errors.Join(err, root.Close())
	}
	s.server, s.rootByToken, s.tokenByFolder = nil, nil, nil
	return err
}
