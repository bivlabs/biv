package processes

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

const (
	problemInvalidJSON      = "invalid_json"
	problemSequenceGap      = "sequence_gap"
	problemIdentityMismatch = "identity_mismatch"
	problemAdmissionMissing = "admission_missing"
)

func loadSession(path string) (*session, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: process journal is not a regular file: %s", os.ErrInvalid, filepath.Base(path))
	}
	file, err := os.OpenFile(path, os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	problem := recordlog.Problem{Kind: "process", ID: strings.TrimSuffix(filepath.Base(path), ".jsonl"), File: path}
	var admitted *Record
	corruption := func(sequence uint64, code string) error {
		value := problem
		value.Sequence, value.Code = sequence, code
		if admitted != nil {
			value.Attributed = true
			value.Workspace, value.RequestID = admitted.Owner.Workspace, admitted.Request.RequestID
			value.OwnerRunID, value.SessionID = admitted.Owner.RunID, admitted.Owner.SessionID
		}
		return &recordlog.Corruption{Problem: value, Cause: ErrInvalid}
	}
	return readSession(file, func(raw []byte, sequence uint64) (Event, error) {
		var event Event
		if json.Unmarshal(raw, &event) != nil {
			return Event{}, corruption(sequence, problemInvalidJSON)
		}
		if event.ProcessID != "" && event.ProcessID != problem.ID ||
			event.Process != nil && event.Process.ID != "" && event.Process.ID != problem.ID {
			admitted = nil
			return Event{}, corruption(sequence, problemIdentityMismatch)
		}
		if admitted != nil && event.Process != nil &&
			(event.Process.ID != admitted.ID || event.Process.Request.RequestID != admitted.Request.RequestID ||
				!sameStart(*admitted, event.Process.Owner, event.Process.Request)) {
			admitted = nil
			return Event{}, corruption(sequence, problemIdentityMismatch)
		}
		if event.Sequence != sequence {
			return Event{}, corruption(sequence, problemSequenceGap)
		}
		if sequence == 1 {
			if event.Process == nil || !validAdmission(*event.Process) {
				return Event{}, corruption(sequence, problemAdmissionMissing)
			}
			admitted = event.Process
		}
		return event, nil
	})
}

func validAdmission(record Record) bool {
	if !safeID.MatchString(record.ID) || !safeID.MatchString(record.Owner.RunID) ||
		record.Owner.SessionID != "" && !safeID.MatchString(record.Owner.SessionID) ||
		!filepath.IsAbs(record.Owner.Workspace) || !safeID.MatchString(record.Request.RequestID) {
		return false
	}
	request := record.Request
	if len(request.Argv) == 0 || request.Argv[0] == "" || request.Timeout < 0 || request.Timeout > 86400 ||
		request.PTY && !validSize(request.Cols, request.Rows) ||
		!request.PTY && (request.Cols != 0 || request.Rows != 0) {
		return false
	}
	var size int
	for _, arg := range request.Argv {
		size += len(arg)
	}
	return size <= 64<<10
}
