package parts

type ConversationRemoveLabels struct {
	RemovedUntil         string
	Removed              string
	RemovedUntitledUntil string
	RemovedUntitled      string
	Restored             string
	RestoredUntitled     string
	Deleted              string
	DeletedUntitled      string
	LowercaseUntitled    bool
}

var koConversationRemove = ConversationRemoveLabels{
	RemovedUntil:         "“%s” 지웠어요 · %s까지 되살릴 수 있어요",
	Removed:              "“%s” 지웠어요",
	RemovedUntitledUntil: "%s를 지웠어요 · %s까지 되살릴 수 있어요",
	RemovedUntitled:      "%s를 지웠어요",
	Restored:             "“%s” 되살렸어요",
	RestoredUntitled:     "%s를 되살렸어요",
	Deleted:              "“%s” 완전히 지웠어요",
	DeletedUntitled:      "%s를 완전히 지웠어요",
}

var enConversationRemove = ConversationRemoveLabels{
	RemovedUntil:         "Removed “%s” · bring back until %s",
	Removed:              "Removed “%s”",
	RemovedUntitledUntil: "Removed the %s · bring back until %s",
	RemovedUntitled:      "Removed the %s",
	Restored:             "Brought back “%s”",
	RestoredUntitled:     "Brought back the %s",
	Deleted:              "Deleted “%s” for good",
	DeletedUntitled:      "Deleted the %s for good",
	LowercaseUntitled:    true,
}
