package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/processes"
)

type EditorRequest struct {
	drafts.Key
	RequestID        string   `json:"request_id"`
	ExpectedRevision uint64   `json:"expected_revision"`
	Argv             []string `json:"argv"`
	Cols             int      `json:"cols"`
	Rows             int      `json:"rows"`
	Timeout          int      `json:"timeout_seconds"`
}

type EditorFinish struct {
	RequestID        string `json:"request_id"`
	ExpectedRevision uint64 `json:"expected_revision"`
	ContentSHA256    string `json:"content_sha256"`
}

type EditorReceipt struct {
	EditorID  string         `json:"editor_id"`
	RequestID string         `json:"request_id"`
	Draft     drafts.Receipt `json:"draft"`
}

type Editor struct {
	ID             string            `json:"id"`
	CreatedAt      time.Time         `json:"created_at"`
	Request        EditorRequest     `json:"request"`
	Process        *processes.Record `json:"process,omitempty"`
	Text           *string           `json:"text,omitempty"`
	ContentSHA256  string            `json:"content_sha256,omitempty"`
	CandidateError string            `json:"candidate_error,omitempty"`
	Saved          *drafts.Receipt   `json:"saved,omitempty"`
	Discarded      bool              `json:"discarded"`
}

type editorRecord struct {
	Version   int             `json:"version"`
	CreatedAt time.Time       `json:"created_at"`
	Request   EditorRequest   `json:"request"`
	ProcessID string          `json:"process_id"`
	Finish    *EditorFinish   `json:"finish,omitempty"`
	Saved     *drafts.Receipt `json:"saved,omitempty"`
	Discarded bool            `json:"discarded"`
}

func validateEditor(request EditorRequest) error {
	if request.Key.Validate() != nil || !safeID.MatchString(request.RequestID) ||
		request.ExpectedRevision == math.MaxUint64 ||
		len(request.Argv) == 0 || len(request.Argv) > 128 || request.Argv[0] == "" ||
		request.Cols < 1 || request.Cols > 500 || request.Rows < 1 || request.Rows > 200 ||
		request.Timeout < 1 || request.Timeout > 86400 {
		return fmt.Errorf("%w: invalid editor scope, command, dimensions or timeout", ErrInvalid)
	}
	size := 0
	for _, arg := range request.Argv {
		size += len(arg)
		if strings.ContainsRune(arg, 0) || !utf8.ValidString(arg) {
			return ErrInvalid
		}
	}
	if size > 64<<10 {
		return fmt.Errorf("%w: editor argv exceeds 64 KiB", ErrInvalid)
	}
	return nil
}

func (e *Engine) editorPath(id string) string {
	return filepath.Join(e.config.Directory, "editors", id)
}

func (e *Engine) loadEditor(id string) (editorRecord, error) {
	if !safeID.MatchString(id) {
		return editorRecord{}, ErrInvalid
	}
	file, err := os.Open(filepath.Join(e.editorPath(id), "session.json"))
	if errors.Is(err, os.ErrNotExist) {
		return editorRecord{}, ErrNotFound
	}
	if err != nil {
		return editorRecord{}, err
	}
	data, readErr := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err := errors.Join(readErr, file.Close()); err != nil {
		return editorRecord{}, err
	}
	var record editorRecord
	if len(data) > 1<<20 {
		return record, ErrInvalid
	}
	if err := json.Unmarshal(data, &record); err != nil {
		return record, err
	}
	if record.Version != 1 || validateEditor(record.Request) != nil {
		return record, fmt.Errorf("%w: invalid editor record", ErrInvalid)
	}
	return record, nil
}

func (e *Engine) StartEditor(ctx context.Context, request EditorRequest) (Editor, error) {
	if err := validateEditor(request); err != nil {
		return Editor{}, err
	}
	request.Argv = append([]string(nil), request.Argv...)
	identity, _ := json.Marshal(struct {
		drafts.Key
		RequestID string `json:"request_id"`
	}{request.Key, request.RequestID})
	id := fmt.Sprintf("%x", sha256.Sum256(identity))
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return Editor{}, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return Editor{}, err
	}
	record, err := e.loadEditor(id)
	if err == nil {
		if !reflect.DeepEqual(record.Request, request) {
			return Editor{}, fmt.Errorf("%w: editor request ID reused with different content", ErrConflict)
		}
		if record.ProcessID != "" || record.Saved != nil || record.Discarded {
			return e.editorSnapshot(id, record, true)
		}
	} else if !errors.Is(err, ErrNotFound) {
		return Editor{}, err
	} else {
		if err := e.checkWorkspaceAvailableLocked(request.Workspace); err != nil {
			return Editor{}, err
		}
		current, err := e.Drafts.Get(ctx, request.Key)
		if err != nil {
			return Editor{}, err
		}
		if current.Revision != request.ExpectedRevision {
			return Editor{}, drafts.ErrConflict
		}
		info, err := os.Stat(request.Workspace)
		if err != nil || !info.IsDir() {
			return Editor{}, fmt.Errorf("%w: editor workspace must exist", ErrInvalid)
		}
		directory := filepath.Dir(e.editorPath(id))
		if err := os.MkdirAll(directory, 0700); err != nil {
			return Editor{}, err
		}
		entries, err := os.ReadDir(directory)
		if err != nil {
			return Editor{}, err
		}
		active := 0
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			prior, err := e.loadEditor(entry.Name())
			if err != nil {
				return Editor{}, err
			}
			if prior.Request.Key == request.Key && prior.Saved == nil && !prior.Discarded {
				active++
			}
		}
		if active >= 32 {
			return Editor{}, fmt.Errorf("%w: finish or discard an existing editor candidate of this draft scope first", ErrConflict)
		}
		prepared, err := os.MkdirTemp(directory, ".prepare-")
		if err != nil {
			return Editor{}, err
		}
		defer os.RemoveAll(prepared)
		record = editorRecord{Version: 1, CreatedAt: time.Now().UTC(), Request: request}
		if err := writeEditorFile(prepared, "draft.txt", []byte(current.Text)); err != nil {
			return Editor{}, err
		}
		data, _ := json.Marshal(record)
		if err := writeEditorFile(prepared, "session.json", data); err != nil {
			return Editor{}, err
		}
		if err := os.Rename(prepared, e.editorPath(id)); err != nil {
			return Editor{}, err
		}
		parent, err := os.Open(directory)
		if err != nil {
			return Editor{}, err
		}
		if err := errors.Join(parent.Sync(), parent.Close()); err != nil {
			return Editor{}, err
		}
	}
	if err := e.checkWorkspaceAvailableLocked(request.Workspace); err != nil {
		return Editor{}, err
	}
	filename, err := filepath.Abs(filepath.Join(e.editorPath(id), "draft.txt"))
	if err != nil {
		return Editor{}, err
	}
	argv := append(append([]string(nil), request.Argv...), filename)
	e.mu.Unlock()
	process, err := e.Processes.StartGuarded(ctx, processes.Owner{
		RunID: "editor-" + id, SessionID: request.SessionID, Workspace: request.Workspace},
		processes.Start{RequestID: request.RequestID, Argv: argv, Timeout: request.Timeout,
			PTY: true, Cols: request.Cols, Rows: request.Rows},
		func() (func(), error) {
			e.mu.Lock()
			var err error
			if e.closed {
				err = ErrClosed
			} else if held := e.checkWorkspaceAvailableLocked(request.Workspace); held != nil {
				err = held
			} else {
				var current editorRecord
				current, err = e.loadEditor(id)
				if err == nil && (current.Saved != nil || current.Discarded) {
					err = fmt.Errorf("%w: editor candidate was already finished", ErrConflict)
				}
			}
			if err != nil {
				e.mu.Unlock()
				return nil, err
			}
			return e.mu.Unlock, nil
		})
	e.mu.Lock()
	if err != nil {
		return Editor{}, err
	}
	if e.closed {
		return Editor{}, ErrClosed
	}
	record, err = e.loadEditor(id)
	if err != nil {
		return Editor{}, err
	}
	record.ProcessID = process.ID
	if err := e.saveEditor(id, record); err != nil {
		return Editor{}, err
	}
	return e.editorSnapshot(id, record, true)
}

func (e *Engine) Editor(id string) (Editor, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return Editor{}, ErrClosed
	}
	record, err := e.loadEditor(id)
	if err != nil {
		return Editor{}, err
	}
	return e.editorSnapshot(id, record, true)
}

func (e *Engine) Editors(key drafts.Key) ([]Editor, error) {
	if err := key.Validate(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrClosed
	}
	entries, err := os.ReadDir(filepath.Join(e.config.Directory, "editors"))
	if errors.Is(err, os.ErrNotExist) {
		return []Editor{}, nil
	}
	if err != nil {
		return nil, err
	}
	editors := []Editor{}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		record, err := e.loadEditor(entry.Name())
		if err != nil {
			return nil, err
		}
		if record.Request.Key != key || record.Saved != nil || record.Discarded {
			continue
		}
		editor, err := e.editorSnapshot(entry.Name(), record, false)
		if err != nil {
			return nil, err
		}
		editors = append(editors, editor)
	}
	sort.Slice(editors, func(i, j int) bool { return editors[i].CreatedAt.Before(editors[j].CreatedAt) })
	return editors, nil
}

func (e *Engine) editorSnapshot(id string, record editorRecord, content bool) (Editor, error) {
	out := Editor{ID: id, CreatedAt: record.CreatedAt, Request: record.Request, Saved: record.Saved, Discarded: record.Discarded}
	processID := record.ProcessID
	if processID == "" {
		for _, process := range e.Processes.List() {
			if process.Owner.RunID == "editor-"+id && process.Request.RequestID == record.Request.RequestID {
				processID = process.ID
				break
			}
		}
	}
	if processID != "" {
		process, _, err := e.Processes.Status(processID)
		if err != nil {
			return Editor{}, err
		}
		if process.Owner.RunID != "editor-"+id || process.Owner.Workspace != record.Request.Workspace {
			return Editor{}, fmt.Errorf("%w: editor process identity differs", ErrConflict)
		}
		out.Process = &process
		if process.State == processes.Running {
			return out, nil
		}
	}
	if record.Saved != nil || record.Discarded || !content {
		return out, nil
	}
	text, err := readEditorText(e.editorPath(id))
	if err != nil {
		out.CandidateError = err.Error()
		return out, nil
	}
	out.Text, out.ContentSHA256 = &text, fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
	return out, nil
}

func (e *Engine) FinishEditor(ctx context.Context, id string, finish EditorFinish) (EditorReceipt, error) {
	hash, hashErr := hex.DecodeString(finish.ContentSHA256)
	if !safeID.MatchString(finish.RequestID) || hashErr != nil || len(hash) != 32 || finish.ExpectedRevision == math.MaxUint64 {
		return EditorReceipt{}, ErrInvalid
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return EditorReceipt{}, ErrClosed
	}
	record, err := e.loadEditor(id)
	if err != nil {
		return EditorReceipt{}, err
	}
	if record.Saved != nil {
		if record.Finish == nil || *record.Finish != finish {
			return EditorReceipt{}, fmt.Errorf("%w: editor already saved with another finish request", ErrConflict)
		}
		return EditorReceipt{id, finish.RequestID, *record.Saved}, e.cleanEditorCandidate(id)
	}
	editor, err := e.editorSnapshot(id, record, true)
	if err != nil {
		return EditorReceipt{}, err
	}
	if record.Discarded || editor.Process == nil || editor.Process.State == processes.Running {
		return EditorReceipt{}, fmt.Errorf("%w: only a finished editor candidate can be saved", ErrConflict)
	}
	if editor.Text == nil {
		return EditorReceipt{}, fmt.Errorf("%w: %s", ErrInvalid, editor.CandidateError)
	}
	if editor.ContentSHA256 != finish.ContentSHA256 {
		return EditorReceipt{}, fmt.Errorf("%w: editor candidate changed", ErrConflict)
	}
	requestID := fmt.Sprintf("%x", sha256.Sum256([]byte("editor-finish:"+id+":"+finish.RequestID)))
	receipt, err := e.Drafts.Put(ctx, drafts.Change{Key: record.Request.Key, RequestID: requestID,
		ExpectedRevision: finish.ExpectedRevision, Text: *editor.Text})
	if err != nil {
		return EditorReceipt{}, err
	}
	record.ProcessID, record.Finish, record.Saved = editor.Process.ID, &finish, &receipt
	if err := e.saveEditor(id, record); err != nil {
		return EditorReceipt{}, err
	}
	if err := e.cleanEditorCandidate(id); err != nil {
		return EditorReceipt{}, err
	}
	return EditorReceipt{id, finish.RequestID, receipt}, nil
}

func (e *Engine) DiscardEditor(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrClosed
	}
	record, err := e.loadEditor(id)
	if err != nil {
		return err
	}
	editor, err := e.editorSnapshot(id, record, false)
	if err != nil {
		return err
	}
	if editor.Process != nil && editor.Process.State == processes.Running {
		return fmt.Errorf("%w: cancel the editor process before discarding its candidate", ErrConflict)
	}
	record.Discarded = true
	if err := e.saveEditor(id, record); err != nil {
		return err
	}
	e.Processes.CancelRun("editor-" + id)
	return e.cleanEditorCandidate(id)
}

func (e *Engine) cleanEditorCandidate(id string) error {
	directory := e.editorPath(id)
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != "session.json" {
			if err := os.RemoveAll(filepath.Join(directory, entry.Name())); err != nil {
				return err
			}
		}
	}
	dir, err := os.Open(directory)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func (e *Engine) saveEditor(id string, record editorRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return writeEditorFile(e.editorPath(id), "session.json", data)
}

func writeEditorFile(directory, name string, data []byte) (err error) {
	file, err := os.CreateTemp(directory, ".write-")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer func() {
		if removeErr := os.Remove(temp); !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}()
	_, writeErr := file.Write(data)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(temp, filepath.Join(directory, name)); err != nil {
		return err
	}
	dir, err := os.Open(directory)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func readEditorText(directory string) (string, error) {
	file, err := os.OpenFile(filepath.Join(directory, "draft.txt"), os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.Join(fmt.Errorf("%w: editor candidate must be a regular file", ErrInvalid), err, file.Close())
	}
	text, readErr := drafts.ReadText(file)
	return text, errors.Join(readErr, file.Close())
}
