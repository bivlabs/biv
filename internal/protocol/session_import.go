package protocol

import "fmt"

const MaxSessionImportBytes = 16 << 20

type SessionImport struct {
	File                 string `json:"file"`
	SHA256               string `json:"sha256"`
	SourceSessionID      string `json:"source_session_id,omitempty"`
	Messages             int    `json:"messages"`
	DroppedProviderState int    `json:"dropped_provider_state"`
	OmittedImages        int    `json:"omitted_images"`
}

func (i SessionImport) Words() string {
	words := fmt.Sprintf("imported %s · %s", i.File, importCount(i.Messages, "message", "messages"))
	if i.DroppedProviderState > 0 {
		words += " · " + importCount(i.DroppedProviderState, "provider record dropped", "provider records dropped")
	}
	if i.OmittedImages > 0 {
		words += " · " + importCount(i.OmittedImages, "image not imported", "images not imported")
	}
	return words
}

func importCount(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
