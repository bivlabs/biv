package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/bivlabs/biv/internal/protocol"
)

type ImportedSession struct {
	Run       protocol.Run
	SessionID string
	Import    protocol.SessionImport
}

func (c *Client) ImportSession(ctx context.Context, workspace, requestID, file string, data []byte) (_ ImportedSession, err error) {
	if err := (protocol.DraftKey{Workspace: workspace}).Validate(); err != nil {
		return ImportedSession{}, err
	}
	if requestID == "" || file == "" || len(data) == 0 || len(data) > protocol.MaxSessionImportBytes {
		return ImportedSession{}, fmt.Errorf("%w: an import needs a request ID, a file name and 1 byte to 16 MiB", protocol.ErrInvalid)
	}
	query := url.Values{"workspace": {workspace}, "request_id": {requestID}, "file": {file}}
	response, err := c.requestAs(ctx, http.MethodPost, "/v1/sessions/import?"+query.Encode(), "application/x-ndjson", data)
	if err != nil {
		return ImportedSession{}, err
	}
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	if err := checkResponse(response); err != nil {
		return ImportedSession{}, err
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return ImportedSession{}, err
	}
	var run protocol.Run
	if err := json.Unmarshal(raw, &run); err != nil {
		return ImportedSession{}, err
	}
	var receipt struct {
		SessionID string `json:"session_id"`
		Request   struct {
			Mode   string                  `json:"mode"`
			Import *protocol.SessionImport `json:"import"`
		} `json:"request"`
	}
	if json.Unmarshal(raw, &receipt) != nil || protocol.ValidateID(receipt.SessionID) != nil || receipt.Request.Mode != "import" ||
		receipt.Request.Import == nil || receipt.Request.Import.File != file {
		return ImportedSession{}, fmt.Errorf("%w: the import receipt is not an import root of this file", protocol.ErrProtocol)
	}
	return ImportedSession{Run: run, SessionID: receipt.SessionID, Import: *receipt.Request.Import}, nil
}
