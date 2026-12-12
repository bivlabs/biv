package parts

type PictureLabels struct {
	PasteWithheld string
	DropAsText    string
	SentTextOnly  string
	NothingSent   string
}

var picturesKO = PictureLabels{
	PasteWithheld: "사진은 보내지 않기로 해서 첨부하지 않았어요.",
	DropAsText:    "사진은 보내지 않기로 해서 경로를 글자로 남겼어요.",
	SentTextOnly:  "사진은 보내지 않기로 해서 글만 보냈어요.",
	NothingSent:   "사진은 보내지 않기로 해서 아무것도 보내지 않았어요.",
}

var picturesEN = PictureLabels{
	PasteWithheld: "You asked not to send pictures, so this one wasn't attached.",
	DropAsText:    "You asked not to send pictures, so the path stays as text.",
	SentTextOnly:  "You asked not to send pictures, so Biv sent only your words.",
	NothingSent:   "You asked not to send pictures, so nothing was sent.",
}
