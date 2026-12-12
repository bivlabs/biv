package items

import (
	"encoding/json"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

func ConversationRemoval(i p.Item) (parts.ConversationRemoval, bool) {
	if i.Kind != p.ItemTool || i.State != p.ItemCompleted || i.Detail == nil || i.Detail.Tool != "remove_conversation" {
		return parts.ConversationRemoval{}, false
	}
	var result struct {
		Action       string `json:"action"`
		Done         bool   `json:"done"`
		Conversation *struct {
			Title string `json:"title"`
		} `json:"conversation"`
		Until *time.Time `json:"until"`
	}
	if json.Unmarshal([]byte(i.Detail.Output), &result) != nil || !result.Done || result.Conversation == nil {
		return parts.ConversationRemoval{}, false
	}
	r := parts.ConversationRemoval{Title: result.Conversation.Title}
	switch result.Action {
	case "remove":
		r.Outcome = parts.ConversationRemoved
		if result.Until != nil {
			r.RestoreBy = result.Until.Local()
		}
	case "restore":
		r.Outcome = parts.ConversationRestored
	case "delete_now":
		r.Outcome = parts.ConversationDeleted
	default:
		return parts.ConversationRemoval{}, false
	}
	return r, true
}
