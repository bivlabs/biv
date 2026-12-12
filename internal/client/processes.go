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

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) Process(ctx context.Context, id string) (protocol.Process, error) {
	if err := protocol.ValidateID(id); err != nil {
		return protocol.Process{}, err
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/processes/"+id, nil)
	if err != nil {
		return protocol.Process{}, err
	}
	var record protocol.Process
	if err := json.Unmarshal(data, &record); err != nil {
		return protocol.Process{}, err
	}
	if record.ID != id {
		return protocol.Process{}, fmt.Errorf("%w: process ID differs", protocol.ErrProtocol)
	}
	return record, nil
}

func (c *Client) Processes(ctx context.Context) ([]protocol.Process, error) {
	data, err := c.call(ctx, http.MethodGet, "/v1/processes", nil)
	if err != nil {
		return nil, err
	}
	var records []protocol.Process
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, err
	}
	return records, nil
}

func (c *Client) StartProcess(ctx context.Context, run string, request protocol.ProcessStart) (protocol.Process, error) {
	if err := protocol.ValidateID(run); err != nil {
		return protocol.Process{}, err
	}
	if err := request.Validate(); err != nil {
		return protocol.Process{}, err
	}
	body, err := json.Marshal(request)
	if err != nil {
		return protocol.Process{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/runs/"+run+"/processes", body)
	if err != nil {
		return protocol.Process{}, err
	}
	var record protocol.Process
	if err := json.Unmarshal(data, &record); err != nil {
		return protocol.Process{}, err
	}
	if record.Owner.RunID != run || !reflect.DeepEqual(record.Request, request) {
		return protocol.Process{}, fmt.Errorf("%w: process admission differs from request", protocol.ErrProtocol)
	}
	return record, nil
}

func (c *Client) WriteProcess(ctx context.Context, id string, request protocol.ProcessInput) (protocol.ProcessReceipt, error) {
	if err := protocol.ValidateID(request.RequestID); err != nil {
		return protocol.ProcessReceipt{}, err
	}
	if len(request.Data) > 64<<10 || len(request.Data) == 0 && !request.EOF {
		return protocol.ProcessReceipt{}, fmt.Errorf("%w: process input needs bytes or EOF, at most 64 KiB", protocol.ErrInvalid)
	}
	return c.processReceipt(ctx, id, "stdin", request.RequestID, request)
}

func (c *Client) ResizeProcess(ctx context.Context, id string, request protocol.ProcessResize) (protocol.ProcessReceipt, error) {
	if err := protocol.ValidateID(request.RequestID); err != nil {
		return protocol.ProcessReceipt{}, err
	}
	if request.Cols < 1 || request.Cols > 500 || request.Rows < 1 || request.Rows > 200 {
		return protocol.ProcessReceipt{}, fmt.Errorf("%w: invalid terminal dimensions", protocol.ErrInvalid)
	}
	return c.processReceipt(ctx, id, "resize", request.RequestID, request)
}

func (c *Client) processReceipt(ctx context.Context, id, action, requestID string, request any) (protocol.ProcessReceipt, error) {
	if err := protocol.ValidateID(id); err != nil {
		return protocol.ProcessReceipt{}, err
	}
	body, err := json.Marshal(request)
	if err != nil {
		return protocol.ProcessReceipt{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/processes/"+id+"/"+action, body)
	if err != nil {
		return protocol.ProcessReceipt{}, err
	}
	var receipt protocol.ProcessReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return protocol.ProcessReceipt{}, err
	}
	if receipt.ProcessID != id || receipt.RequestID != requestID {
		return protocol.ProcessReceipt{}, fmt.Errorf("%w: process receipt differs from request", protocol.ErrProtocol)
	}
	return receipt, nil
}

func (c *Client) CancelProcess(ctx context.Context, id string) error {
	if err := protocol.ValidateID(id); err != nil {
		return err
	}
	_, err := c.call(ctx, http.MethodPost, "/v1/processes/"+id+"/cancel", nil)
	return err
}

type SessionProcesses struct {
	Stopped []protocol.Process
	Kept    []protocol.Process
	Failed  []ProcessStopFailure
}

type ProcessStopFailure struct {
	Process protocol.Process
	Err     error
}

func (c *Client) StopSessionProcesses(ctx context.Context, sessionIDs []string) (SessionProcesses, error) {
	var result SessionProcesses
	records, err := c.Processes(ctx)
	if err != nil {
		return result, err
	}
	var failures []error
	for _, record := range records {
		if record.State != protocol.Running || !slices.Contains(sessionIDs, record.Owner.SessionID) {
			continue
		}
		if record.Request.Keep {
			result.Kept = append(result.Kept, record)
			continue
		}
		if err := c.CancelProcess(ctx, record.ID); err != nil {
			result.Failed = append(result.Failed, ProcessStopFailure{Process: record, Err: err})
			failures = append(failures, fmt.Errorf("stop process %s: %w", record.ID, err))
			continue
		}
		result.Stopped = append(result.Stopped, record)
	}
	return result, errors.Join(failures...)
}

func (c *Client) ProcessEvents(ctx context.Context, id string, after uint64, consume func(protocol.ProcessEvent) error) (cursor uint64, err error) {
	cursor = after
	if err := protocol.ValidateID(id); err != nil {
		return cursor, err
	}
	response, err := c.request(ctx, http.MethodGet, "/v1/processes/"+id+"/events?after="+strconv.FormatUint(after, 10), nil)
	if err != nil {
		return cursor, err
	}
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	if err := checkResponse(response); err != nil {
		return cursor, err
	}
	decoder := json.NewDecoder(response.Body)
	for {
		var event protocol.ProcessEvent
		if err := decoder.Decode(&event); errors.Is(err, io.EOF) {
			return cursor, nil
		} else if err != nil {
			return cursor, fmt.Errorf("read Biv Core process event: %w", err)
		}
		if event.ProcessID != id || event.Sequence != cursor+1 {
			return cursor, fmt.Errorf("%w: process event identity or cursor differs", protocol.ErrProtocol)
		}
		if err := consume(event); err != nil {
			return cursor, err
		}
		cursor = event.Sequence
	}
}
