package client

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/internal/protocol"
)

var (
	ErrErasureChanged = errors.New("the erasure scope changed; show the new scope and ask again")
)

func (c *Client) ForgetMemory(ctx context.Context, key protocol.MemoryKey, restore bool) (protocol.MemoryForgetResult, error) {
	if err := key.Validate(); err != nil {
		return protocol.MemoryForgetResult{}, err
	}
	return c.forgetRecord(ctx, key, restore, "forget-"+rand.Text(), "")
}

func (c *Client) forgetRecord(ctx context.Context, key protocol.MemoryKey, restore bool, requestID, notify string) (protocol.MemoryForgetResult, error) {
	current, err := c.MemoryNote(ctx, key)
	if err != nil {
		return protocol.MemoryForgetResult{}, err
	}
	result, err := c.forget(ctx, protocol.MemoryForgetRequest{Scope: key.Scope, Workspace: key.Workspace, ID: key.ID,
		RequestID: requestID, ExpectedRevision: current.Revision, Restore: restore, NotifyRunID: notify})
	if err != nil {
		return result, err
	}
	if result.Entry.MemoryKey != key {
		return result, fmt.Errorf("%w: forget result names another record", protocol.ErrProtocol)
	}
	return result, nil
}

func (c *Client) forget(ctx context.Context, request protocol.MemoryForgetRequest) (protocol.MemoryForgetResult, error) {
	if err := request.Validate(); err != nil {
		return protocol.MemoryForgetResult{}, err
	}
	body, err := json.Marshal(request)
	if err != nil {
		return protocol.MemoryForgetResult{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/memory/forget", body)
	if err != nil {
		return protocol.MemoryForgetResult{}, err
	}
	var result protocol.MemoryForgetResult
	if err := json.Unmarshal(data, &result); err != nil {
		return result, err
	}
	entry := result.Entry
	if request.Source != nil && (entry.Scope != "workspace" || entry.Workspace != request.Workspace ||
		entry.Metadata == nil || entry.Metadata.Type != protocol.MemoryMarkType) ||
		result.Notice != nil && result.Notice.RunID != request.NotifyRunID {
		return result, fmt.Errorf("%w: forget result differs from the request", protocol.ErrProtocol)
	}
	return result, nil
}

func (c *Client) EraseScope(ctx context.Context, workspace string, records []protocol.MemoryKey) (protocol.MemoryErasureScope, error) {
	keys, err := erasureKeys(workspace, records)
	if err != nil {
		return protocol.MemoryErasureScope{}, err
	}
	return c.eraseScope(ctx, keys)
}

func (c *Client) eraseScope(ctx context.Context, keys []protocol.MemoryKey) (protocol.MemoryErasureScope, error) {
	body, err := json.Marshal(protocol.MemoryErasureRequest{Records: keys})
	if err != nil {
		return protocol.MemoryErasureScope{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/memory/erasures", body)
	if err != nil {
		return protocol.MemoryErasureScope{}, err
	}
	var scope protocol.MemoryErasureScope
	if err := json.Unmarshal(data, &scope); err != nil {
		return scope, err
	}
	scoped := scope.Keys()
	if scope.Token == "" || slices.ContainsFunc(keys, func(key protocol.MemoryKey) bool { return !slices.Contains(scoped, key) }) {
		return scope, fmt.Errorf("%w: erasure scope lacks a requested record or its token", protocol.ErrProtocol)
	}
	return scope, nil
}

func (c *Client) ConfirmErase(ctx context.Context, workspace string, scope protocol.MemoryErasureScope, owner protocol.OwnerInput) (protocol.MemoryErasureReceipt, error) {
	keys, err := erasureKeys(workspace, scope.Keys())
	if err != nil {
		return protocol.MemoryErasureReceipt{}, err
	}
	if scope.Token == "" || !protocol.GoalDigest(scope.SHA256) {
		return protocol.MemoryErasureReceipt{}, fmt.Errorf("%w: confirm a scope returned by EraseScope", protocol.ErrInvalid)
	}
	request := protocol.MemoryErasureRequest{Records: keys, Token: scope.Token, RequestID: "erase-" + scope.SHA256, OwnerInput: &owner}
	if err := request.Validate(); err != nil {
		return protocol.MemoryErasureReceipt{}, err
	}
	body, err := json.Marshal(request)
	if err != nil {
		return protocol.MemoryErasureReceipt{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/memory/erasures", body)
	var response *HTTPError
	if errors.As(err, &response) && response.Status == http.StatusConflict {
		return protocol.MemoryErasureReceipt{}, fmt.Errorf("%w: %w", ErrErasureChanged, err)
	}
	if err != nil {
		return protocol.MemoryErasureReceipt{}, err
	}
	var receipt protocol.MemoryErasureReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return receipt, err
	}
	if receipt.Erasure != request.RequestID {
		return receipt, fmt.Errorf("%w: erasure receipt names another request", protocol.ErrProtocol)
	}
	return receipt, nil
}

func erasureKeys(workspace string, records []protocol.MemoryKey) ([]protocol.MemoryKey, error) {
	workspace = filepath.Clean(workspace)
	if !filepath.IsAbs(workspace) {
		return nil, fmt.Errorf("%w: an erasure needs an absolute workspace", protocol.ErrInvalid)
	}
	keys := slices.Clone(records)
	for i := range keys {
		if keys[i].Scope == "workspace" && keys[i].Workspace == "" {
			keys[i].Workspace = workspace
		}
		if keys[i].Scope == "workspace" && keys[i].Workspace != workspace {
			return nil, fmt.Errorf("%w: an erasure record belongs to another workspace", protocol.ErrInvalid)
		}
	}
	if err := (protocol.MemoryErasureRequest{Records: keys}).Validate(); err != nil {
		return nil, err
	}
	return keys, nil
}

func (c *Client) ApplyMemoryRequests(ctx context.Context, workspace, runID string) (protocol.MemoryRequestResult, error) {
	workspace = filepath.Clean(workspace)
	if !filepath.IsAbs(workspace) || protocol.ValidateID(runID) != nil {
		return protocol.MemoryRequestResult{}, fmt.Errorf("%w: memory requests need an absolute workspace and a run ID", protocol.ErrInvalid)
	}
	var owned []memoryEvent
	_, _, reply, found, err := c.finalReply(ctx, runID, func(event protocol.Event) {
		if e, ok := memoryEventOf(event); ok && e.speaker == "owner" {
			owned = append(owned, e)
		}
	})
	if err != nil || !found || len(owned) == 0 {
		return protocol.MemoryRequestResult{}, err
	}
	requests, found, err := protocol.ParseMemoryRequests(reply)
	if err != nil || !found {
		return protocol.MemoryRequestResult{}, err
	}
	runs, err := c.memoryRuns(ctx, workspace)
	if err != nil {
		return protocol.MemoryRequestResult{}, err
	}
	apply := memoryApply{client: c, workspace: workspace, runID: runID, owned: owned}
	for _, session := range runs.conversation {
		index := slices.IndexFunc(session, func(r workspaceRun) bool { return r.ID == runID })
		if index < 0 {
			continue
		}
		apply.earlier = session[:index]
		for _, r := range session {
			if r.ID != runID && r.State == protocol.Running {
				apply.notify = r.ID
			}
		}
	}
	return apply.run(ctx, requests)
}

type memoryApply struct {
	client        *Client
	workspace     string
	runID, notify string
	owned         []memoryEvent
	earlier       []workspaceRun
	earlierEvents []memoryEvent
	earlierRead   bool
	result        protocol.MemoryRequestResult
	erase         []protocol.MemoryKey
	eraseRequests []protocol.MemoryRequest
}

func (a *memoryApply) run(ctx context.Context, requests []protocol.MemoryRequest) (protocol.MemoryRequestResult, error) {
	sum := sha256.Sum256([]byte(a.runID))
	prefix := fmt.Sprintf("memory-%x-", sum[:12])
	for index, request := range requests {
		if err := a.apply(ctx, request, prefix+strconv.Itoa(index)); err != nil {
			return a.result, err
		}
	}
	if len(a.erase) == 0 {
		return a.result, nil
	}
	scope, err := a.client.eraseScope(ctx, a.erase)
	if reason, refused := refusal(err); refused {
		for _, request := range a.eraseRequests {
			a.skip(request, reason)
		}
		return a.result, nil
	}
	if err != nil {
		return a.result, err
	}
	a.result.Erasures = append(a.result.Erasures, scope)
	return a.result, nil
}

func (a *memoryApply) apply(ctx context.Context, request protocol.MemoryRequest, requestID string) error {
	if request.Quote != "" {
		if request.Name != "" || request.Scope != "" || request.Op == protocol.MemoryRestore {
			a.skip(request, "a quote is only for forgetting words not recorded yet")
			return nil
		}
		return a.forgetWords(ctx, request, requestID)
	}
	key := protocol.MemoryKey{Scope: request.Scope, ID: request.Name}
	if key.Scope == "workspace" {
		key.Workspace = a.workspace
	}
	if key.Validate() != nil {
		a.skip(request, "needs the scope (user or workspace) and name shown in loaded memory")
		return nil
	}
	if request.Op == protocol.MemoryErase {
		return a.addErasure(ctx, request, key)
	}
	result, err := a.client.forgetRecord(ctx, key, request.Op == protocol.MemoryRestore, requestID, a.notify)
	if reason, refused := refusal(err); refused {
		a.skip(request, reason)
		return nil
	}
	if err != nil {
		return err
	}
	if request.Op == protocol.MemoryRestore {
		a.result.Restored++
	} else if result.Entry.Retracted {
		a.result.Retracted++
	}
	return nil
}

func (a *memoryApply) forgetWords(ctx context.Context, request protocol.MemoryRequest, requestID string) error {
	source, reason, err := a.locate(ctx, request.Quote)
	if err != nil {
		return err
	}
	if reason != "" {
		a.skip(request, reason)
		return nil
	}
	_, err = a.client.forget(ctx, protocol.MemoryForgetRequest{Scope: "workspace", Workspace: a.workspace,
		RequestID: requestID, Source: &source, NotifyRunID: a.notify})
	if reason, refused := refusal(err); refused {
		a.skip(request, reason)
		return nil
	}
	if err != nil {
		return err
	}
	a.result.Retracted++
	if request.Op == protocol.MemoryErase {
		a.skip(request, "words not recorded yet cannot be erased; they were forgotten instead")
	}
	return nil
}

func (a *memoryApply) addErasure(ctx context.Context, request protocol.MemoryRequest, key protocol.MemoryKey) error {
	entry, err := a.client.MemoryNote(ctx, key)
	if reason, refused := refusal(err); refused {
		a.skip(request, reason)
		return nil
	}
	switch {
	case err != nil:
		return err
	case entry.Erased:
		a.skip(request, "already erased")
	case !entry.Metadata.Typed():
		a.skip(request, "only typed records and forget marks are erased")
	case !slices.Contains(a.erase, key):
		a.erase, a.eraseRequests = append(a.erase, key), append(a.eraseRequests, request)
	}
	return nil
}

func (a *memoryApply) locate(ctx context.Context, quote string) (protocol.MemoryForgetSource, string, error) {
	if !a.earlierRead {
		for _, r := range a.earlier {
			if r.State == protocol.Running {
				continue
			}
			_, err := a.client.Events(ctx, r.ID, 0, func(event protocol.Event) error {
				if e, ok := memoryEventOf(event); ok && e.speaker == "owner" {
					a.earlierEvents = append(a.earlierEvents, e)
				}
				return nil
			})
			if err != nil {
				return protocol.MemoryForgetSource{}, "", err
			}
		}
		a.earlierRead = true
	}
	for _, events := range [][]memoryEvent{a.earlierEvents, a.owned} {
		matches := quoteMatches(events, quote)
		switch {
		case len(matches) == 1:
			return matches[0], "", nil
		case len(matches) > 1:
			return protocol.MemoryForgetSource{}, fmt.Sprintf("the words appear %d times in the user's messages; quote more of them", len(matches)), nil
		}
	}
	return protocol.MemoryForgetSource{}, "the words are not in the user's messages of this session", nil
}

func quoteMatches(events []memoryEvent, quote string) []protocol.MemoryForgetSource {
	var matches []protocol.MemoryForgetSource
	length := utf8.RuneCountInString(quote)
	for _, e := range events {
		for offset := 0; offset < len(e.text); {
			i := strings.Index(e.text[offset:], quote)
			if i < 0 {
				break
			}
			start := utf8.RuneCountInString(e.text[:offset+i])
			matches = append(matches, protocol.MemoryForgetSource{RunID: e.runID, Sequence: e.sequence, Start: start, End: start + length})
			_, size := utf8.DecodeRuneInString(e.text[offset+i:])
			offset += i + size
		}
	}
	return matches
}

func (a *memoryApply) skip(request protocol.MemoryRequest, reason string) {
	target := request.Scope + " " + request.Name
	if request.Quote != "" {
		quote := request.Quote
		if utf8.RuneCountInString(quote) > 40 {
			quote = string([]rune(quote)[:40]) + "…"
		}
		target = strconv.Quote(quote)
	}
	a.result.Skipped = append(a.result.Skipped, request.Op+" "+target+": "+reason)
}

func refusal(err error) (string, bool) {
	var response *HTTPError
	switch {
	case errors.As(err, &response) && response.Status == http.StatusNotFound:
		return "no record of that name", true
	case errors.As(err, &response) && response.Status >= 400 && response.Status < 500:
		return response.Message, true
	case errors.Is(err, protocol.ErrInvalid):
		return err.Error(), true
	}
	return "", false
}
