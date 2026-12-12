package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
)

type LSPDocumentSnapshot struct {
	Path        string `json:"path"`
	URI         string `json:"uri"`
	Version     int    `json:"version"`
	SHA256      string `json:"sha256"`
	AfterSHA256 string `json:"after_sha256"`
	Text        string `json:"text"`
	Current     bool   `json:"current"`
}

type LSPEditFile struct {
	Path         string `json:"path"`
	URI          string `json:"uri"`
	Version      int    `json:"version"`
	BeforeSHA256 string `json:"before_sha256"`
	AfterSHA256  string `json:"after_sha256"`
	Text         string `json:"text"`
}

type LSPEditCandidate struct {
	Index     int             `json:"index"`
	Title     string          `json:"title"`
	Kind      string          `json:"kind"`
	Available bool            `json:"available"`
	Reason    string          `json:"reason,omitempty"`
	SHA256    string          `json:"sha256,omitempty"`
	Files     []LSPEditFile   `json:"files"`
	Diff      json.RawMessage `json:"diff"`
}

func lspTextHash(text string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
}

func validateLSPCandidates(result LSPResult) error {
	if result.Query == nil {
		if len(result.Documents) != 0 || len(result.Candidates) != 0 || (LSPQueryRequest{Method: result.Method}).ProposesEdits() {
			return fmt.Errorf("%w: edit evidence lacks its query", ErrProtocol)
		}
		return nil
	}
	query := result.Query
	if !query.ProposesEdits() || query.Validate() != nil || query.Method != result.Method || query.Path != result.Path ||
		len(result.Documents) == 0 || len(result.Documents) > 64 || len(result.Candidates) > 128 {
		return fmt.Errorf("%w: invalid edit query evidence", ErrProtocol)
	}
	documents := map[string]LSPDocumentSnapshot{}
	paths := map[string]bool{query.Path: true}
	for _, path := range query.Documents {
		paths[path] = true
	}
	bytes := 0
	for _, doc := range result.Documents {
		if _, repeated := documents[doc.URI]; repeated || !paths[doc.Path] || !(LSPQueryRequest{Path: doc.Path}).validPath() || doc.Version < 1 ||
			doc.URI == "" || doc.SHA256 != lspTextHash(doc.Text) || doc.Current && doc.AfterSHA256 != doc.SHA256 ||
			result.Current && !doc.Current {
			return fmt.Errorf("%w: invalid captured document", ErrProtocol)
		}
		bytes += len(doc.Text)
		documents[doc.URI] = doc
		delete(paths, doc.Path)
	}
	if bytes > 4<<20 || len(paths) != 0 {
		return fmt.Errorf("%w: excessive captured document text", ErrProtocol)
	}
	source, ok := documents[result.URI]
	if !ok || source.Path != result.Path || source.Version != result.DocumentVersion ||
		source.SHA256 != result.DocumentSHA256 {
		return fmt.Errorf("%w: source differs from captured documents", ErrProtocol)
	}
	for index, candidate := range result.Candidates {
		if candidate.Index != index {
			return fmt.Errorf("%w: candidate order changed", ErrProtocol)
		}
		if !candidate.Available {
			if candidate.Reason == "" || candidate.SHA256 != "" || len(candidate.Files) != 0 {
				return fmt.Errorf("%w: unsupported candidate claims an editable result", ErrProtocol)
			}
			continue
		}
		if !result.Current || candidate.Reason != "" || len(candidate.Files) == 0 || len(candidate.Files) > 32 {
			return fmt.Errorf("%w: candidate lacks current evidence", ErrProtocol)
		}
		seen := map[string]bool{}
		for _, file := range candidate.Files {
			doc, ok := documents[file.URI]
			if !ok || seen[file.Path] || file.Path != doc.Path || file.Version != doc.Version ||
				file.BeforeSHA256 != doc.SHA256 || file.AfterSHA256 != lspTextHash(file.Text) || len(file.Text) > 1<<20 {
				return fmt.Errorf("%w: candidate file differs from captured evidence", ErrProtocol)
			}
			seen[file.Path] = true
		}
		want := candidate.SHA256
		candidate.Available, candidate.SHA256 = false, ""
		body, err := json.Marshal(struct {
			ServerID  string           `json:"server_id"`
			Query     *LSPQueryRequest `json:"query"`
			Candidate LSPEditCandidate `json:"candidate"`
		}{result.ServerID, query, candidate})
		if err != nil || want != lspTextHash(string(body)) {
			return fmt.Errorf("%w: selected candidate digest differs from its full preview", ErrProtocol)
		}
	}
	return nil
}

type LSPEditRequest struct {
	RequestID string          `json:"request_id"`
	ServerID  string          `json:"server_id"`
	Query     LSPQueryRequest `json:"query"`
}

func (input LSPEditRequest) Validate() error {
	if ValidateID(input.RequestID) != nil || ValidateID(input.ServerID) != nil || !input.Query.ProposesEdits() {
		return ErrInvalid
	}
	return input.Query.Validate()
}

type LSPEditReview struct {
	Request LSPEditRequest `json:"request"`
	Reply   LSPQueryReply  `json:"reply"`
}

func DecodeLSPEditReview(event Event) (LSPEditReview, error) {
	var fields struct {
		Review *LSPEditReview `json:"lsp_edit_review"`
	}
	if json.Unmarshal(event.raw, &fields) != nil || event.Kind != "lsp_edit_reviewed" || fields.Review == nil ||
		fields.Review.Request.Validate() != nil || fields.Review.Reply.Result.ServerID != fields.Review.Request.ServerID {
		return LSPEditReview{}, fmt.Errorf("%w: invalid LSP review event", ErrProtocol)
	}
	review := *fields.Review
	if review.Reply.Result.Query == nil || !reflect.DeepEqual(*review.Reply.Result.Query, review.Request.Query) {
		return LSPEditReview{}, fmt.Errorf("%w: LSP review changed the query", ErrProtocol)
	}
	return review, nil
}

type LSPEditDecision struct {
	RequestID      string `json:"request_id"`
	ReviewSequence uint64 `json:"review_sequence"`
	CandidateIndex int    `json:"candidate_index"`
	SHA256         string `json:"sha256"`
	Decision       string `json:"decision"`
}

func (input LSPEditDecision) Validate() error {
	hash, err := hex.DecodeString(input.SHA256)
	if ValidateID(input.RequestID) != nil || input.ReviewSequence == 0 || input.CandidateIndex < 0 ||
		err != nil || len(hash) != 32 || input.Decision != "approve" && input.Decision != "deny" {
		return ErrInvalid
	}
	return nil
}

type LSPFileResult struct {
	Path   string `json:"path"`
	State  string `json:"state"`
	SHA256 string `json:"sha256,omitempty"`
	Error  string `json:"error,omitempty"`
}

type LSPEditReceipt struct {
	Input                LSPEditDecision `json:"input"`
	State                string          `json:"state"`
	Files                []LSPFileResult `json:"files"`
	Error                string          `json:"error,omitempty"`
	SynchronizationError string          `json:"synchronization_error,omitempty"`
}

func DecodeLSPEditReceipt(event Event) (LSPEditReceipt, error) {
	var fields struct {
		Receipt *LSPEditReceipt `json:"lsp_edit_receipt"`
	}
	if json.Unmarshal(event.raw, &fields) != nil || fields.Receipt == nil || fields.Receipt.Input.Validate() != nil ||
		fields.Receipt.Input.ReviewSequence >= event.Sequence {
		return LSPEditReceipt{}, fmt.Errorf("%w: invalid LSP edit receipt", ErrProtocol)
	}
	receipt := *fields.Receipt
	switch receipt.State {
	case "attempted":
		if event.Kind != "lsp_edit_started" || receipt.Input.Decision != "approve" {
			return LSPEditReceipt{}, ErrProtocol
		}
	case "denied":
		if event.Kind != "lsp_edit_finished" || receipt.Input.Decision != "deny" || len(receipt.Files) != 0 {
			return LSPEditReceipt{}, ErrProtocol
		}
	case "applied", "failed", "partial", "unverified":
		if event.Kind != "lsp_edit_finished" || receipt.Input.Decision != "approve" ||
			receipt.State == "applied" && (receipt.Error != "" || len(receipt.Files) == 0) {
			return LSPEditReceipt{}, ErrProtocol
		}
	default:
		return LSPEditReceipt{}, ErrProtocol
	}
	for _, file := range receipt.Files {
		if !(LSPQueryRequest{Path: file.Path}).validPath() ||
			receipt.State == "applied" && (file.State != "applied" || file.Error != "") {
			return LSPEditReceipt{}, ErrProtocol
		}
		switch file.State {
		case "applied", "unverified", "rejected", "not_started":
		default:
			return LSPEditReceipt{}, ErrProtocol
		}
		if file.State == "applied" {
			hash, err := hex.DecodeString(file.SHA256)
			if err != nil || len(hash) != 32 {
				return LSPEditReceipt{}, ErrProtocol
			}
		}
	}
	return receipt, nil
}
