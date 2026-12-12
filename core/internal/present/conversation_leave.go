package present

func ConversationLeaveSaid(lang Lang, on bool) string {
	words := &en
	if lang == Korean {
		words = &ko
	}
	d := words[conversationLeaveOff]
	if on {
		d = words[conversationLeaveOn]
	}
	if d.Next == "" {
		return d.Title
	}
	return d.Title + " " + d.Next
}
