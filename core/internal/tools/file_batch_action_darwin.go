package tools

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"

	"github.com/bivlabs/biv/core/internal/provider"
)

func (e Executor) PrepareBatchAction(call provider.ToolCall, receipts []CreationReceipt, trash BatchTrash) (*PreparedFileBatch, error) {
	if !e.Policy.Write {
		return nil, ErrPermission
	}
	var args struct {
		Targets []BatchTarget `json:"targets"`
	}
	if call.Name != "file_batch" {
		return nil, ErrArguments
	}
	if err := decode(call.Arguments, &args); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(e.Workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for _, t := range args.Targets {
		if t.Destination == "" && trash == nil {
			return nil, ErrPermission
		}
		for _, p := range []string{t.Source, t.Destination} {
			if p == "" {
				continue
			}
			if !exactFilePath(p) {
				return nil, ErrArguments
			}
			if err := e.refuseProtected(p); err != nil {
				return nil, err
			}
			if err := checkWriteScope(root, e.Policy.WriteScope, p); err != nil {
				return nil, err
			}
		}
	}
	b, err := PrepareFileBatch(e.Workspace, args.Targets, receipts)
	if err == nil && receipts == nil && b.needsOwner && e.CreationDir != "" {
		b.needsOwner = slices.ContainsFunc(b.items, func(i batchItem) bool { return !e.ownsFile(i.Source, i.file) })
	}
	return b, err
}

func (b *PreparedFileBatch) confirmationItems() []batchItem {
	items := slices.Clone(b.items)
	slices.SortFunc(items, func(a, b batchItem) int { return cmp.Compare(a.Source, b.Source) })
	return items
}

func (b *PreparedFileBatch) Confirmation() (Action, string) {
	a := Action{Class: "protected_file_batch", Summary: "Move the listed files to their destinations or Trash"}
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	for _, item := range b.confirmationItems() {
		a.Targets = append(a.Targets, ActionTarget{Kind: "source", Value: item.Source})
		if item.Destination != "" {
			a.Targets = append(a.Targets, ActionTarget{Kind: "destination", Value: item.Destination})
		} else {
			a.Targets = append(a.Targets, ActionTarget{Kind: "trash", Value: item.Source})
		}
		_ = enc.Encode(struct {
			BatchTarget
			File                            FileIdentity
			SourceParent, DestinationParent FileObject
		}{item.BatchTarget, item.file, item.sourceParent, item.destParent})
	}
	return a, hex.EncodeToString(hash.Sum(nil))
}

func (b *PreparedFileBatch) Recheck() error {
	root, err := os.Open(b.workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	return preflightItems(root, b.items)
}
