package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) postRun(ctx context.Context, request protocol.Request) (json.RawMessage, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("encode run request: %w", err)
	}
	if request.WorkDisposition.Version != 0 {
		return c.workCall(ctx, http.MethodPost, "/v1/runs", body, http.StatusAccepted)
	}
	return c.call(ctx, http.MethodPost, "/v1/runs", body)
}

func (c *Client) Submit(ctx context.Context, request protocol.Request) (protocol.Run, error) {
	if err := request.Validate(); err != nil {
		return protocol.Run{}, err
	}
	if request.MemoryMode != "" && request.SessionID != "" {
		return protocol.Run{}, fmt.Errorf("%w: change an established memory mode through memory controls", protocol.ErrInvalid)
	}
	if request.MemoryScope != "" && request.MemoryQuery == "" {
		query := request.Prompt
		if len(query) > 4096 {
			query = strings.ToValidUTF8(query[:4096], "")
		}
		request.MemoryQuery = strings.TrimSpace(query)
	}
	data, err := c.postRun(ctx, request)
	var refused *HTTPError
	if request.WorkDisposition.Resume == nil && request.SessionID != "" && errors.As(err, &refused) &&
		refused.Status == http.StatusConflict && refused.Code == "binding_mismatch" {
		control, controlErr := c.MemoryControls(ctx, request.Workspace, request.SessionID)
		if controlErr != nil {
			return protocol.Run{}, controlErr
		}
		if control.Mode != protocol.MemoryModeOn {
			request.MemoryMode = control.Mode
		}
		request.SessionID, request.Compact = "", false
		if err := request.Validate(); err != nil {
			return protocol.Run{}, err
		}
		data, err = c.postRun(ctx, request)
	}
	if err != nil {
		return protocol.Run{}, err
	}
	var run protocol.Run
	if err := json.Unmarshal(data, &run); err != nil {
		return protocol.Run{}, err
	}
	if err := checkWorkAdmission(data, request); err != nil {
		return protocol.Run{}, err
	}
	if request.MemoryMode != "" || request.MemoryExtraction != nil {
		if err := checkMemoryAdmission(run, request); err != nil {
			return protocol.Run{}, err
		}
	}
	var attachmentReceipt struct {
		Request struct {
			Images    []protocol.ImageRef `json:"images"`
			Reasoning protocol.Reasoning  `json:"reasoning"`
		} `json:"request"`
	}
	if err := json.Unmarshal(data, &attachmentReceipt); err != nil {
		return protocol.Run{}, err
	}
	if !slices.Equal(attachmentReceipt.Request.Images, request.Images) {
		return protocol.Run{}, fmt.Errorf("%w: run receipt changed its selected images", protocol.ErrProtocol)
	}
	slotChoseEffort := request.ModelSlot != "" && request.Model == "" && request.Reasoning == (protocol.Reasoning{})
	if attachmentReceipt.Request.Reasoning != request.Reasoning && !slotChoseEffort {
		return protocol.Run{}, fmt.Errorf("%w: run receipt changed its reasoning settings", protocol.ErrProtocol)
	}
	if request.Fork != nil || request.AutoSkills != nil {
		var recorded struct {
			SessionID string           `json:"session_id"`
			Request   protocol.Request `json:"request"`
		}
		if err := json.Unmarshal(data, &recorded); err != nil {
			return protocol.Run{}, err
		}
		r := recorded.Request
		if request.Fork != nil {
			if r.Fork == nil || *r.Fork != *request.Fork || r.RequestID != request.RequestID ||
				recorded.SessionID != run.ID || r.SessionID != "" ||
				r.AllowWrite != request.AllowWrite || r.AllowExec != request.AllowExec ||
				r.AllowMemoryWrite != request.AllowMemoryWrite || r.ApprovalPolicy != request.ApprovalPolicy {
				return protocol.Run{}, fmt.Errorf("%w: fork receipt changed its source, session or explicit grants", protocol.ErrProtocol)
			}
		}
		if wanted := request.AutoSkills; wanted != nil {
			sameRoute := r.Provider == request.Provider && r.Auth == request.Auth && r.Model == request.Model
			if request.ModelSlot != "" && request.Model == "" {
				sameRoute = r.ModelSlot == request.ModelSlot
			}
			if r.AutoSkills == nil || !sameRoute || r.AutoSkills.MaxCalls != wanted.MaxCalls || r.AutoSkills.MaxBytes != wanted.MaxBytes || r.AutoSkills.Tasks != wanted.Tasks ||
				!slices.Equal(r.AutoSkills.Candidates, wanted.Candidates) || !slices.Equal(r.Skills, request.Skills) ||
				r.RequestID != request.RequestID || r.Workspace != request.Workspace ||
				r.SessionID != request.SessionID || r.Mode != request.Mode ||
				r.AllowWrite != request.AllowWrite || r.AllowExec != request.AllowExec ||
				r.AllowMemoryWrite != request.AllowMemoryWrite || r.ApprovalPolicy != request.ApprovalPolicy ||
				r.MemoryScope != request.MemoryScope || r.Research != request.Research ||
				!reflect.DeepEqual(r.Browser, request.Browser) || !slices.Equal(r.LSPServers, request.LSPServers) ||
				r.MaxTasks != request.MaxTasks || r.TaskTurns != request.TaskTurns {
				return protocol.Run{}, fmt.Errorf("%w: automatic skill receipt changed its candidates, budget, route or grants", protocol.ErrProtocol)
			}
		}
	}
	return run, nil
}

func (c *Client) Snapshot(ctx context.Context, id string) (protocol.Run, error) {
	if err := protocol.ValidateID(id); err != nil {
		return protocol.Run{}, err
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/runs/"+id, nil)
	if err != nil {
		return protocol.Run{}, err
	}
	var run protocol.Run
	if err := json.Unmarshal(data, &run); err != nil {
		return protocol.Run{}, err
	}
	if run.ID != id {
		return protocol.Run{}, fmt.Errorf("%w: snapshot run ID differs", protocol.ErrProtocol)
	}
	return run, nil
}

func (c *Client) List(ctx context.Context) ([]protocol.Run, error) {
	data, err := c.call(ctx, http.MethodGet, "/v1/runs", nil)
	if err != nil {
		return nil, err
	}
	var runs []protocol.Run
	if err := json.Unmarshal(data, &runs); err != nil {
		return nil, fmt.Errorf("decode run list: %w", err)
	}
	return runs, nil
}

func (c *Client) Cancel(ctx context.Context, id string) error {
	if err := protocol.ValidateID(id); err != nil {
		return err
	}
	_, err := c.call(ctx, http.MethodPost, "/v1/runs/"+id+"/cancel", nil)
	return err
}

func (c *Client) Events(ctx context.Context, id string, after uint64, consume func(protocol.Event) error) (cursor uint64, err error) {
	cursor = after
	if err := protocol.ValidateID(id); err != nil {
		return cursor, err
	}
	response, err := c.request(ctx, http.MethodGet,
		"/v1/runs/"+id+"/events?after="+strconv.FormatUint(after, 10), nil)
	if err != nil {
		return cursor, err
	}
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	if err := checkResponse(response); err != nil {
		return cursor, err
	}
	decoder := json.NewDecoder(response.Body)
	for {
		var event protocol.Event
		if err := decoder.Decode(&event); errors.Is(err, io.EOF) {
			return cursor, nil
		} else if err != nil {
			return cursor, fmt.Errorf("read Biv Core event: %w", err)
		}
		if event.Sequence != cursor+1 || event.RunID != id {
			return cursor, fmt.Errorf("%w: event run or cursor differs", protocol.ErrProtocol)
		}
		if err := consume(event); err != nil {
			return cursor, err
		}
		cursor = event.Sequence
	}
}
