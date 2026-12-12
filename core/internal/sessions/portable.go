package sessions

import (
	"github.com/bivlabs/biv/core/internal/provider"
)

func PortableMessages(messages []provider.Message, own func(int) bool) (portable []provider.Message, dropped, restored int) {
	portable = make([]provider.Message, 0, len(messages))
	for i, message := range messages {
		switch {
		case message.Native == nil:
		case own(i):
			restored++
		default:
			message.Native = nil
			dropped++
			if message.Content == "" && len(message.ToolCalls) == 0 && len(message.Images) == 0 {
				continue
			}
		}
		portable = append(portable, message)
	}
	return portable, dropped, restored
}
