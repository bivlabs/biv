package modelroster

import "context"

type State interface {
	Choose(ctx context.Context, in ChoiceInput) (ChoiceResult, error)
	ConversationRoute(thread string) (*Choice, error)
	Default() (*Default, error)
	EffortIntent(thread string) (string, error)
	Get() (Document, error)
	Models(name string) ([]string, error)
	PlanSwitch(thread string) (bool, error)
	Put(ctx context.Context, input Document) (Document, error)
	SetDefault(ctx context.Context, value *Default) (*Default, error)
	SetSlots(ctx context.Context, input []Slot) ([]Slot, error)
	Slot(name string) (Slot, bool, error)
	Slots() ([]Slot, error)
}
