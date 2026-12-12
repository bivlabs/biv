package browser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/core/admission"
	"github.com/bivlabs/biv/core/internal/research"
)

const MaxTextBytes = 256 << 10

type Request struct {
	URL         string
	Profile     string
	Interactive bool
	Loop        bool
	Workspace   string
	RunID       string
	RequestID   string
}

type Link struct {
	Text string `json:"text"`
	URL  string `json:"url"`
}

type Result struct {
	RequestedURL string    `json:"requested_url"`
	FinalURL     string    `json:"final_url,omitempty"`
	Mode         string    `json:"mode"`
	Profile      string    `json:"profile,omitempty"`
	FetchedAt    time.Time `json:"fetched_at"`
	Title        string    `json:"title,omitempty"`
	Text         string    `json:"text"`
	Links        []Link    `json:"links,omitempty"`
	SHA256       string    `json:"sha256"`
	Complete     bool      `json:"complete"`
	Truncated    bool      `json:"truncated"`
	Settled      bool      `json:"settled"`
	Blocked      int       `json:"blocked_requests"`
	Layout       *Layout   `json:"layout,omitempty"`
}

func (m *Manager) Read(ctx context.Context, request Request) (result Result, err error) {
	result.RequestedURL, result.Profile = request.URL, request.Profile
	result.Mode = "fresh"
	if request.Profile != "" {
		result.Mode = "profile"
	}
	defer func() {
		result.FetchedAt = time.Now().UTC()
		sum := sha256.Sum256([]byte(result.Text))
		result.SHA256 = hex.EncodeToString(sum[:])
		if err != nil {
			result.Complete = false
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	stop := context.AfterFunc(m.ctx, cancel)
	defer stop()
	if err := m.checkURL(request.URL, nil); err != nil {
		return result, err
	}
	m.closePage(request.Workspace, request.RunID)
	executable, err := m.executable(ctx, request.Loop)
	if err != nil {
		return result, err
	}
	var dataDir, profileDir string
	var origins []string
	if request.Profile != "" {
		profile, directory, profileErr := m.profile(request.Profile)
		if profileErr != nil {
			return result, profileErr
		}
		if !profile.Ready {
			return result, ErrProfilePending
		}
		origins = profile.Origins
		if err := m.checkURL(request.URL, origins); err != nil {
			return result, err
		}
		profileDir = directory
	}
	release, err := m.pool.Acquire(ctx, admission.Owner{
		Workspace: request.Workspace, RunID: request.RunID, RequestID: request.RequestID,
		Interactive: request.Interactive, ExclusiveKey: profileDir,
	})
	if err != nil {
		return result, err
	}
	defer release()
	if profileDir != "" {
		unlock, err := lockProfile(profileDir)
		if err != nil {
			return result, err
		}
		defer func() { err = errors.Join(err, unlock()) }()
		dataDir = filepath.Join(profileDir, "data")
	} else {
		dataDir, err = os.MkdirTemp("", "biv-core-chromium-")
		if err != nil {
			return result, err
		}
		defer func() { err = errors.Join(err, os.RemoveAll(dataDir)) }()
	}
	args := []string{"--headless=new", "--remote-debugging-pipe", "--user-data-dir=" + dataDir,
		"--no-first-run", "--no-default-browser-check", "--disable-background-networking",
		"--disable-sync", "--disable-component-update", "--disable-extensions",
		"--disable-quic", "--no-proxy-server", "--window-size=1280,900"}
	if profileDir == "" {
		args = append(args, mockKeychain)
	}
	conn, err := startPipe(ctx, executable, append(args, "about:blank"))
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	return m.readPage(ctx, conn, request.URL, origins, result)
}

func (m *Manager) checkURL(raw string, origins []string) error {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 8192 || u.Host == "" || u.User != nil ||
		u.Scheme != "https" && !(m.allowLocal && u.Scheme == "http") {
		return errors.New("browser reading requires an explicit HTTPS URL without credentials")
	}
	host := strings.ToLower(u.Hostname())
	if !m.allowLocal && (host == "localhost" || !strings.Contains(host, ".") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal")) {
		return errors.New("local browser destinations are not available")
	}
	if !m.allowLocal {
		if err := research.ValidateURL(raw); err != nil {
			return err
		}
	}
	if origins != nil {
		for _, origin := range origins {
			if u.Scheme+"://"+u.Host == origin {
				return nil
			}
		}
		return fmt.Errorf("URL origin is outside the selected browser profile")
	}
	return nil
}

func trimResult(result *Result) {
	if len(result.Text) > MaxTextBytes {
		text := result.Text[:MaxTextBytes]
		for !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
		result.Text, result.Truncated = text, true
	}
	result.Complete = result.Settled && !result.Truncated && result.Blocked == 0
}
