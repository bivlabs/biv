package openai

import (
	"encoding/json"

	"github.com/bivlabs/biv/core/internal/provider"
)

var _ provider.PictureHolder = (*Client)(nil)

func (*Client) HoldsPictures(input provider.Input) bool {
	withheld := false
	for _, m := range input.Messages {
		if withheld && m.Native != nil && m.Native.Provider == provider.OpenAI {
			for _, raw := range m.Native.Blocks {
				var item struct {
					Type string `json:"type"`
				}
				if json.Unmarshal(raw, &item) == nil && item.Type == "compaction" {
					return true
				}
			}
		}
		withheld = withheld || m.PicturesWithheld > 0
	}
	return false
}
