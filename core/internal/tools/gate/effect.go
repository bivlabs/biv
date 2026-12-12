package gate

import (
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/protocol"
)

func Effect(danger *tools.Danger) protocol.Effect {
	if danger != nil {
		if danger.Sends {
			return protocol.EffectOutbound
		}
		switch danger.Class {
		case "git_push", "publish", "deploy", "remote_write":
			return protocol.EffectOutbound
		case "discard_changes", "delete_recursive", "delete_outside", "overwrite_outside", "mcp_destructive", "computer_irreversible", "browser_irreversible", "protected_file_batch", tools.ReplaceFileClass:
			return protocol.EffectIrreversible
		}
	}
	return protocol.EffectUnknown
}
