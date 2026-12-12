package client

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"unicode/utf8"
)

func comparisonReviewContext(original json.RawMessage) (json.RawMessage, error) {
	if len(original) == 0 {
		return nil, nil
	}
	var event, review, target map[string]json.RawMessage
	if err := json.Unmarshal(original, &event); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(event["review"], &review); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(review["target"], &target); err != nil {
		return nil, err
	}
	sourceSHA := fmt.Sprintf("%x", sha256.Sum256(original))
	readable := make(map[string]json.RawMessage)
	if raw := target["entries"]; len(raw) != 0 {
		var entries []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if _, exists := entry["content"]; !exists {
				continue
			}
			rawEntry, err := json.Marshal(entry)
			if err != nil {
				return nil, err
			}
			var file struct {
				Path    string `json:"path"`
				Kind    string `json:"kind"`
				Size    int64  `json:"size"`
				SHA256  string `json:"sha256"`
				Content []byte `json:"content"`
			}
			if err := json.Unmarshal(rawEntry, &file); err != nil {
				return nil, err
			}
			ref, err := json.Marshal(struct {
				RunID    json.RawMessage `json:"run_id"`
				Sequence json.RawMessage `json:"sequence"`
				Field    string          `json:"field"`
				Path     json.RawMessage `json:"path"`
			}{event["run_id"], event["sequence"], "review_file", entry["path"]})
			if err != nil {
				return nil, err
			}
			delete(entry, "content")
			entry["content_ref"] = ref
			if file.Path == "" || file.Kind != "file" || int64(len(file.Content)) != file.Size ||
				!utf8.Valid(file.Content) || file.SHA256 != fmt.Sprintf("%x", sha256.Sum256(file.Content)) {
				continue
			}
			data, err := json.Marshal(struct {
				Path   string `json:"path"`
				SHA256 string `json:"sha256"`
				Text   string `json:"text"`
			}{file.Path, file.SHA256, string(file.Content)})
			if err != nil {
				return nil, err
			}
			response, err := json.Marshal(struct {
				RunID    json.RawMessage `json:"run_id"`
				Sequence json.RawMessage `json:"sequence"`
				SHA256   string          `json:"event_sha256"`
				Field    string          `json:"field"`
				Data     json.RawMessage `json:"data"`
			}{event["run_id"], event["sequence"], sourceSHA, "review_file", data})
			if err != nil {
				return nil, err
			}
			if len(response) <= 128<<10 {
				readable[file.Path] = ref
			}
		}
		var err error
		target["entries"], err = json.Marshal(entries)
		if err != nil {
			return nil, err
		}
	}
	if raw := review["diff"]; len(raw) != 0 {
		var diff map[string]json.RawMessage
		if err := json.Unmarshal(raw, &diff); err != nil {
			return nil, err
		}
		if raw := diff["changes"]; len(raw) != 0 {
			var changes []map[string]json.RawMessage
			if err := json.Unmarshal(raw, &changes); err != nil {
				return nil, err
			}
			for _, change := range changes {
				var metadata struct {
					Path       string `json:"path"`
					Kind       string `json:"kind"`
					Binary     bool   `json:"binary"`
					Incomplete bool   `json:"incomplete"`
					Truncated  bool   `json:"truncated"`
				}
				encoded, err := json.Marshal(change)
				if err != nil {
					return nil, err
				}
				if err := json.Unmarshal(encoded, &metadata); err != nil {
					return nil, err
				}
				if ref := readable[metadata.Path]; metadata.Kind == "added" && len(ref) != 0 &&
					!metadata.Binary && !metadata.Incomplete && !metadata.Truncated {
					delete(change, "diff")
					change["content_ref"] = ref
				}
			}
			var err error
			diff["changes"], err = json.Marshal(changes)
			if err != nil {
				return nil, err
			}
		}
		var err error
		review["diff"], err = json.Marshal(diff)
		if err != nil {
			return nil, err
		}
	}
	var err error
	review["target"], err = json.Marshal(target)
	if err != nil {
		return nil, err
	}
	event["review"], err = json.Marshal(review)
	if err != nil {
		return nil, err
	}
	event["source_event_sha256"], err = json.Marshal(sourceSHA)
	if err != nil {
		return nil, err
	}
	return json.Marshal(event)
}
