package rpc

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/bivlabs/biv/core/internal/control"
	p "github.com/bivlabs/biv/core/protocol"
)

type viewBlob struct {
	run  p.TurnID
	data string
}

func (v *View) put(run p.TurnID, data string) p.BlobRef {
	b := viewBlob{run, data}
	if ref, ok := v.refs[b]; ok {
		return ref
	}
	v.nextBlob++
	ref := p.BlobRef("blob:" + v.start + ":" + strconv.FormatUint(v.nextBlob, 36))
	v.blobs[ref] = b
	v.refs[b] = ref
	return ref
}

func (v *View) fitItem(i p.Item) p.Item {
	const inline = 128 << 10
	if d := i.Detail; d != nil && (d.Edit != nil || d.Plan != nil || d.Evidence != nil || d.Notice != nil) {
		if encoded, _ := json.Marshal(d); len(encoded) > inline {
			i.DetailRef = v.put(i.Turn, string(encoded))
			i.Detail = nil
		}
	}
	output := ""
	if i.Detail != nil {
		output = i.Detail.Output
	}
	if i.Text == "" && output == "" {
		return i
	}
	if len(i.Text)+len(output) <= inline {
		encoded, _ := json.Marshal(i)
		if len(encoded) <= inline {
			return i
		}
	}
	if i.Text != "" {
		i.TextRef = v.put(i.Turn, i.Text)
		i.Text = ""
	}
	if output != "" {
		i.Detail = new(*i.Detail)
		i.Detail.OutputRef = v.put(i.Turn, output)
		i.Detail.Output = ""
	}
	return i
}

func viewFault(kind p.ErrorKind, message string) *p.Error {
	return &p.Error{Code: p.CodeBiv, Message: message, Data: &p.ErrorData{Kind: kind, Message: message}}
}
func viewDenied() *p.Error {
	return &p.Error{Code: p.CodeBiv, Message: "Reading this view requires access to all workspaces."}
}
func badParams(message string) *p.Error { return &p.Error{Code: p.CodeInvalidParams, Message: message} }

func (v *View) readBlob(ctx context.Context, caller control.Principal, raw json.RawMessage) (json.RawMessage, *p.Error) {
	if !caller.OwnerScope() || !caller.HasGrant("read") {
		return nil, viewDenied()
	}
	var req p.BlobReadParams
	if json.Unmarshal(raw, &req) != nil || req.Blob == "" || req.Offset < 0 || req.Length < 0 || req.Length > 256<<10 {
		return nil, badParams("Use a byte offset and a length of at most 256 KiB.")
	}
	if req.Length == 0 {
		req.Length = 64 << 10
	}
	v.mu.Lock()
	b, ok := v.blobs[req.Blob]
	v.mu.Unlock()
	if !ok {
		return nil, viewFault(p.ErrNotFound, "This content is no longer available.")
	}
	size := int64(len(b.data))
	if req.Offset > size {
		return nil, badParams("The offset is past the end of the content.")
	}
	n := min(int64(req.Length), size-req.Offset)
	result, _ := json.Marshal(p.BlobReadResult{Data: []byte(b.data[req.Offset : req.Offset+n]), Size: size, EOF: req.Offset+n == size})
	return result, nil
}
