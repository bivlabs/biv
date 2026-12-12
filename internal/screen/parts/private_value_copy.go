package parts

type PrivateValueLabels struct {
	Title         string
	TitleFallback string
	Badge         string
	HostLabel     string
	Placeholder   string
	Promise       string
	UseKey        string
	SkipKey       string
}

var privateValueKO = PrivateValueLabels{
	Title:         "%s 키를 넣어 주세요",
	TitleFallback: "비공개 키를 넣어 주세요",
	Badge:         "비공개",
	HostLabel:     "보낼 곳",
	Placeholder:   "키를 입력하거나 붙여 넣어 주세요…",
	Promise:       "이 서비스에만 쓰고 이 컴퓨터에 안전하게 저장해요. 대화에는 남지 않아요.",
	UseKey:        "Enter 저장",
	SkipKey:       "Esc 주지 않기",
}

var privateValueEN = PrivateValueLabels{
	Title:         "Key for %s",
	TitleFallback: "Private key",
	Badge:         "Private",
	HostLabel:     "Sent only to",
	Placeholder:   "Type or paste the key…",
	Promise:       "Kept on this Mac for this service only. Never shown in the conversation.",
	UseKey:        "Enter Save",
	SkipKey:       "Esc Don't give",
}
