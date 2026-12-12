package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
)

type CompletionAudit struct {
	WorkDisposition *WorkDisposition `json:"-"`
	Findings        []AuditFinding   `json:"findings"`
	Problems        []string         `json:"problems,omitempty"`
}

type AuditFinding struct {
	Kind   string `json:"kind"`
	Claim  string `json:"claim,omitempty"`
	File   string `json:"file,omitempty"`
	Line   int    `json:"line,omitempty"`
	Text   string `json:"text"`
	Reason string `json:"reason"`
	RunID  string `json:"run_id,omitempty"`
}

func DecodeCompletionAudit(event Event) (CompletionAudit, error) {
	var fields struct {
		Audit *CompletionAudit `json:"audit"`
	}
	if json.Unmarshal(event.raw, &fields) != nil || event.Kind != "completion_audit" || fields.Audit == nil {
		return CompletionAudit{}, fmt.Errorf("%w: invalid completion audit record", ErrProtocol)
	}
	for _, f := range fields.Audit.Findings {
		if f.Kind == "" || f.Line < 0 {
			return CompletionAudit{}, fmt.Errorf("%w: invalid completion audit finding", ErrProtocol)
		}
	}
	if disposition, err := DecodeWorkDisposition(event); err == nil {
		fields.Audit.WorkDisposition = disposition
	}
	return *fields.Audit, nil
}

func (f AuditFinding) Where() string {
	switch {
	case f.File == "":
		return "final answer"
	case f.Line > 0:
		return fmt.Sprintf("%s:%d", f.File, f.Line)
	}
	return f.File
}

func AuditCounts(findings []AuditFinding) []string {
	kinds := []struct{ kind, one, many string }{
		{"unbacked_claim", "unbacked claim", "unbacked claims"},
		{"placeholder", "new TODO", "new TODOs"},
		{"skipped_test", "skipped test", "skipped tests"},
		{"", "other finding", "other findings"},
	}
	counts := make([]int, len(kinds))
	for _, f := range findings {
		i := len(kinds) - 1
		for j, k := range kinds[:i] {
			if f.Kind == k.kind {
				i = j
				break
			}
		}
		counts[i]++
	}
	var words []string
	for i, n := range counts {
		switch {
		case n == 1:
			words = append(words, "1 "+kinds[i].one)
		case n > 1:
			words = append(words, fmt.Sprintf("%d %s", n, kinds[i].many))
		}
	}
	return words
}

const AuditRefusalHeader = "The completion audit refused the acceptance; fix the code or the claim (data, one finding per line):\n"

const auditRefusalBytes = 12 << 10

func AuditRefusal(findings []AuditFinding) string {
	var b strings.Builder
	b.WriteString(AuditRefusalHeader)
	for i, f := range findings {
		line, _ := json.Marshal(f)
		if b.Len()+len(line)+1 > auditRefusalBytes {
			fmt.Fprintf(&b, "%d more findings were left out\n", len(findings)-i)
			break
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func AuditRefusalIn(prompt string) (findings []AuditFinding, more int, ok bool) {
	i := strings.Index(prompt, AuditRefusalHeader)
	if i < 0 {
		return nil, 0, false
	}
	for _, line := range strings.Split(prompt[i+len(AuditRefusalHeader):], "\n") {
		var f AuditFinding
		if json.Unmarshal([]byte(line), &f) != nil || f.Kind == "" {
			if _, err := fmt.Sscanf(line, "%d more findings were left out", &more); err != nil {
				more = 0
			}
			break
		}
		findings = append(findings, f)
	}
	return findings, more, true
}
