package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) ProposalInbox(ctx context.Context, workspace string) (protocol.ProposalInbox, error) {
	if !filepath.IsAbs(workspace) || filepath.Clean(workspace) != workspace {
		return protocol.ProposalInbox{}, fmt.Errorf("%w: the inbox needs a clean absolute workspace", protocol.ErrInvalid)
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/proposals?"+url.Values{"workspace": {workspace}}.Encode(), nil)
	if err != nil {
		return protocol.ProposalInbox{}, err
	}
	var inbox protocol.ProposalInbox
	if err := json.Unmarshal(data, &inbox); err != nil {
		return protocol.ProposalInbox{}, err
	}
	if inbox.Workspace != workspace {
		return protocol.ProposalInbox{}, fmt.Errorf("%w: the inbox belongs to another workspace", protocol.ErrProtocol)
	}
	return inbox, nil
}

func (c *Client) ChangeProposalState(ctx context.Context, change protocol.ProposalStateChange) (protocol.ProposalStateReceipt, error) {
	if err := change.Validate(); err != nil {
		return protocol.ProposalStateReceipt{}, err
	}
	body, err := json.Marshal(change)
	if err != nil {
		return protocol.ProposalStateReceipt{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/proposals/state", body)
	if err != nil {
		return protocol.ProposalStateReceipt{}, err
	}
	var receipt protocol.ProposalStateReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return protocol.ProposalStateReceipt{}, err
	}
	if receipt.Workspace != change.Workspace || receipt.Key != change.Key || receipt.From != change.From ||
		receipt.To != change.To || receipt.RequestID != change.RequestID || receipt.Revision == 0 || receipt.ChangedAt.IsZero() {
		return protocol.ProposalStateReceipt{}, fmt.Errorf("%w: proposal state receipt differs from the request", protocol.ErrProtocol)
	}
	return receipt, nil
}

func (c *Client) ReportProposals(ctx context.Context, workspace string, entries []protocol.ProposalInboxEntry) ([]protocol.ProposalInboxEntry, error) {
	var reported []protocol.ProposalInboxEntry
	for _, entry := range entries {
		_, err := c.ChangeProposalState(ctx, protocol.NewProposalStateChange(workspace, entry.Key, protocol.ProposalRecorded, protocol.ProposalInReport))
		var refusal *HTTPError
		if errors.As(err, &refusal) && refusal.Status == http.StatusConflict {
			continue
		}
		if err != nil {
			return reported, fmt.Errorf("report proposal %s: %w", entry.Key, err)
		}
		reported = append(reported, entry)
	}
	return reported, nil
}

func (c *Client) InboxAfterRun(ctx context.Context, runID string) ([]protocol.ProposalInboxEntry, error) {
	collection, err := c.CollectProposals(ctx, runID)
	if err != nil {
		return nil, err
	}
	var header struct {
		Request struct {
			Workspace string `json:"workspace"`
		} `json:"request"`
	}
	raw, err := json.Marshal(collection.Run)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return nil, err
	}
	inbox, err := c.ProposalInbox(ctx, header.Request.Workspace)
	if err != nil {
		return nil, err
	}
	return inbox.Recorded(), nil
}

func (c *Client) goalInbox(ctx context.Context, result protocol.GoalResult) *protocol.GoalInbox {
	report := &protocol.GoalInbox{}
	workspace := result.Activity.Goal.Spec.Template.Workspace
	collected := map[string]bool{}
	var recorded *protocol.ProposalInbox
	for _, proposal := range result.Proposals {
		id := proposal.Source.RunID
		if collected[id] {
			continue
		}
		collected[id] = true
		extra := goalReportedItems(result.Proposals, id)
		if len(extra) > 0 && recorded == nil {
			inbox, err := c.ProposalInbox(ctx, workspace)
			if err != nil {
				report.Error = "read the proposal inbox: " + err.Error()
				return report
			}
			recorded = &inbox
		}
		extra = slices.DeleteFunc(extra, func(item protocol.Proposal) bool { return recordedElsewhere(*recorded, item.ID, id) })
		if _, err := c.CollectProposals(ctx, id, extra...); err != nil {
			report.Error = fmt.Sprintf("collect the proposals of run %s: %v", id, err)
			return report
		}
	}
	inbox, err := c.ProposalInbox(ctx, workspace)
	if err != nil {
		report.Error = "read the proposal inbox: " + err.Error()
		return report
	}
	reported, err := c.ReportProposals(ctx, workspace, inbox.Recorded())
	if err != nil {
		report.Error = err.Error()
		return report
	}
	report.Entries, report.Line = reported, protocol.InboxLine(reported)
	return report
}

func goalReportedItems(proposals []protocol.GoalProposal, id string) []protocol.Proposal {
	var items []protocol.Proposal
	for _, proposal := range proposals {
		for _, item := range proposal.Items {
			if proposal.Source.RunID == id && strings.HasPrefix(item.ID, goalReportedPrefix) {
				items = append(items, item)
			}
		}
	}
	return items
}

func recordedElsewhere(inbox protocol.ProposalInbox, item, id string) bool {
	for _, entry := range inbox.Entries {
		for _, source := range entry.Sources {
			if source.ItemID == item && source.RunID != id {
				return true
			}
		}
	}
	return false
}
