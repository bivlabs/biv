package control

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	rootName   = "operator.root"
	ledgerName = "clients.jsonl"
	maxLedger  = 64 << 20
)

type event struct {
	Sequence uint64        `json:"sequence"`
	Previous string        `json:"previous"`
	Kind     string        `json:"kind"`
	Time     time.Time     `json:"time"`
	ClientID string        `json:"client_id,omitempty"`
	Request  *Registration `json:"request,omitempty"`
	MAC      string        `json:"mac"`
}

func Initialize(dir string) error {
	s, err := open(dir, true)
	if err != nil {
		return err
	}
	return s.Close()
}

func Open(dir string) (*Store, error) { return open(dir, false) }

func privateDirectory(dir string) (*os.Root, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, ErrCorrupt
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		root.Close()
		return nil, ErrCorrupt
	}
	return root, nil
}

func privateFile(root *os.Root, name string, flags int) (*os.File, error) {
	file, err := root.OpenFile(name, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || !ok || stat.Nlink != 1 {
		file.Close()
		return nil, ErrCorrupt
	}
	return file, nil
}

func syncDirectory(root *os.Root) error {
	file, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}

func readKey(root *os.Root) ([]byte, error) {
	file, err := privateFile(root, rootName, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(file, 256))
	if err := errors.Join(readErr, file.Close()); err != nil {
		return nil, err
	}
	parts := strings.Split(string(data), "\n")
	if len(parts) != 4 || parts[0] != "biv-core-control-v1" || parts[3] != "" {
		return nil, ErrCorrupt
	}
	key, err := hex.DecodeString(parts[1])
	if err != nil || len(key) != 32 {
		return nil, ErrCorrupt
	}
	digest := sha256.Sum256(key)
	if hex.EncodeToString(digest[:]) != parts[2] {
		return nil, ErrCorrupt
	}
	return key, nil
}

func ReadOperatorToken(dir string) (string, error) {
	root, err := privateDirectory(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	key, err := readKey(root)
	if err != nil {
		return "", err
	}
	defer clear(key)
	return (&Store{key: key}).token("operator", ""), nil
}

func open(dir string, initialize bool) (_ *Store, err error) {
	if initialize {
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		parent, err := os.Open(filepath.Dir(dir))
		if err != nil {
			return nil, err
		}
		if err := errors.Join(parent.Sync(), parent.Close()); err != nil {
			return nil, err
		}
	}
	root, err := privateDirectory(dir)
	if err != nil {
		return nil, err
	}
	s := &Store{root: root, entries: make(map[string]*entry),
		tokens: make(map[[32]byte]*entry), requests: make(map[string]*entry)}
	ready := false
	locked := false
	defer func() {
		if !ready {
			if s.file != nil {
				err = errors.Join(err, s.file.Close())
			}
			if s.lock != nil {
				if locked {
					err = errors.Join(err, syscall.Flock(int(s.lock.Fd()), syscall.LOCK_UN))
				}
				err = errors.Join(err, s.lock.Close())
			}
			clear(s.key)
			err = errors.Join(err, root.Close())
		}
	}()
	s.lock, err = privateFile(root, "authority.lock", os.O_CREATE|os.O_RDWR)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(s.lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, ErrLocked
		}
		return nil, err
	}
	locked = true
	s.key, err = readKey(root)
	newRoot := false
	if errors.Is(err, os.ErrNotExist) && initialize {
		if _, statErr := root.Lstat(ledgerName); !errors.Is(statErr, os.ErrNotExist) {
			return nil, ErrCorrupt
		}
		s.key = make([]byte, 32)
		if _, err := rand.Read(s.key); err != nil {
			return nil, err
		}
		file, err := privateFile(root, rootName, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
		if err != nil {
			return nil, err
		}
		digest := sha256.Sum256(s.key)
		data := []byte("biv-core-control-v1\n" + hex.EncodeToString(s.key) + "\n" + hex.EncodeToString(digest[:]) + "\n")
		n, writeErr := file.Write(data)
		if n != len(data) && writeErr == nil {
			writeErr = io.ErrShortWrite
		}
		if err := errors.Join(writeErr, file.Sync(), file.Close(), syncDirectory(root)); err != nil {
			return nil, err
		}
		newRoot = true
	} else if err != nil {
		return nil, errors.Join(ErrCorrupt, err)
	}
	s.file, err = privateFile(root, ledgerName, os.O_RDWR)
	newLedger := false
	if errors.Is(err, os.ErrNotExist) && newRoot {
		s.file, err = privateFile(root, ledgerName, os.O_CREATE|os.O_EXCL|os.O_RDWR)
		newLedger = err == nil
	}
	if err != nil {
		return nil, errors.Join(ErrCorrupt, err)
	}
	if newLedger {
		if err := s.append(event{Kind: "initialize", Time: time.Now().UTC()}); err != nil {
			return nil, err
		}
		if err := syncDirectory(root); err != nil {
			return nil, err
		}
	} else if err := s.replay(); err != nil {
		return nil, err
	}
	operator := &entry{client: Descriptor{ID: "operator", ClientName: "operator", Operator: true}, done: make(chan struct{})}
	s.mu.Lock()
	s.entries["operator"] = operator
	s.activate(operator, s.token("operator", ""))
	for id, e := range s.entries {
		if id != "operator" {
			s.activate(e, s.token("client", id))
		}
	}
	s.mu.Unlock()
	ready = true
	return s, nil
}

func (s *Store) sign(record event) string {
	record.MAC = ""
	data, _ := json.Marshal(record)
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte("biv-core-control-ledger-v1\x00"))
	mac.Write(data)
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Store) validate(record event) error {
	if record.Sequence != s.sequence+1 || record.Previous != s.previous || record.Time.IsZero() ||
		!hmac.Equal([]byte(record.MAC), []byte(s.sign(record))) {
		return ErrCorrupt
	}
	switch record.Kind {
	case "initialize":
		if s.sequence != 0 || record.ClientID != "" || record.Request != nil {
			return ErrCorrupt
		}
	case "register":
		if s.sequence == 0 || record.Request == nil || len(record.ClientID) != len("client_")+32 ||
			!strings.HasPrefix(record.ClientID, "client_") || s.entries[record.ClientID] != nil {
			return ErrCorrupt
		}
		if _, err := hex.DecodeString(strings.TrimPrefix(record.ClientID, "client_")); err != nil {
			return ErrCorrupt
		}
		request, err := canonicalRequest(*record.Request, false)
		if err != nil || s.requests[request.RequestID] != nil || !request.ExpiresAt.After(record.Time) ||
			request.ExpiresAt.Sub(record.Time) > MaxClientLifetime {
			return ErrCorrupt
		}
		a, _ := json.Marshal(request)
		b, _ := json.Marshal(record.Request)
		if !bytes.Equal(a, b) {
			return ErrCorrupt
		}
	case "revoke":
		e := s.entries[record.ClientID]
		if record.Request != nil || e == nil || e.revoked || e.client.Operator || e.transient {
			return ErrCorrupt
		}
	default:
		return ErrCorrupt
	}
	return nil
}

func (s *Store) accept(record event, size int) {
	s.sequence = record.Sequence
	s.previous = record.MAC
	s.size += int64(size)
	switch record.Kind {
	case "register":
		r := *record.Request
		e := &entry{registrationSequence: record.Sequence, request: r, client: Descriptor{ID: record.ClientID, ClientName: r.ClientName,
			Workspaces: r.Workspaces, Grants: r.Grants, ExpiresAt: r.ExpiresAt, Limits: r.Limits}, done: make(chan struct{})}
		s.entries[record.ClientID] = e
		s.requests[r.RequestID] = e
	case "revoke":
		s.entries[record.ClientID].revoked = true
	}
}

func (s *Store) replay() error {
	info, err := s.file.Stat()
	if err != nil {
		return err
	}
	if info.Size() > maxLedger {
		return ErrCorrupt
	}
	reader := bufio.NewReader(s.file)
	for {
		line, err := reader.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			if s.sequence == 0 {
				return ErrCorrupt
			}
			if len(line) != 0 {
				if err := errors.Join(s.file.Truncate(s.size), s.file.Sync()); err != nil {
					return err
				}
			}
			break
		}
		if err != nil {
			return err
		}
		var record event
		if err := json.Unmarshal(line, &record); err != nil {
			return ErrCorrupt
		}
		canonical, err := json.Marshal(record)
		if err != nil || !bytes.Equal(append(canonical, '\n'), line) {
			return ErrCorrupt
		}
		if err := s.validate(record); err != nil {
			return err
		}
		s.accept(record, len(line))
	}
	_, err = s.file.Seek(0, io.SeekEnd)
	return err
}

func (s *Store) append(record event) error {
	record.Sequence = s.sequence + 1
	record.Previous = s.previous
	record.MAC = s.sign(record)
	if err := s.validate(record); err != nil {
		return err
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if s.size+int64(len(data)) > maxLedger {
		return ErrConflict
	}
	n, err := s.file.Write(data)
	if n != len(data) && err == nil {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = s.file.Sync()
	}
	if err != nil {
		s.broken = true
		for _, e := range s.entries {
			s.end(e)
		}
		return fmt.Errorf("%w: persist capability event: %w", ErrClosed, err)
	}
	s.accept(record, len(data))
	return nil
}
