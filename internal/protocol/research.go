package protocol

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

type SourceResult struct {
	RequestedURL string    `json:"requested_url"`
	FinalURL     string    `json:"final_url,omitempty"`
	FetchedAt    time.Time `json:"fetched_at"`
	StatusCode   int       `json:"status_code,omitempty"`
	ContentType  string    `json:"content_type,omitempty"`
	Text         string    `json:"text"`
	SHA256       string    `json:"sha256"`
	Complete     bool      `json:"complete"`
	Truncated    bool      `json:"truncated"`
}

type SourceRead struct {
	ToolCallID string       `json:"tool_call_id"`
	Result     SourceResult `json:"result"`
	Error      string       `json:"error,omitempty"`
}

func DecodeSourceRead(event Event) (SourceRead, error) {
	var body struct {
		Source *SourceRead `json:"source_read"`
	}
	if json.Unmarshal(event.raw, &body) != nil || event.Kind != "source_read" || body.Source == nil {
		return SourceRead{}, fmt.Errorf("%w: missing source observation", ErrProtocol)
	}
	source := *body.Source
	result := source.Result
	if strings.TrimSpace(source.ToolCallID) == "" || result.FetchedAt.IsZero() ||
		len(result.Text) > 256<<10 || !utf8.ValidString(result.Text) ||
		fmt.Sprintf("%x", sha256.Sum256([]byte(result.Text))) != result.SHA256 ||
		result.Complete && (result.Truncated || source.Error != "" || result.StatusCode < 200 ||
			result.StatusCode >= 300 || result.StatusCode == 206 || result.FinalURL == "") {
		return SourceRead{}, fmt.Errorf("%w: inconsistent source observation", ErrProtocol)
	}
	return source, nil
}
