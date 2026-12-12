package runtools

import (
	"strings"
	"sync"
)

func ListInstruction(prompt string) bool {
	text := strings.TrimSpace(prompt)
	for _, mark := range []string{"?", "？", ".", "!"} {
		if s, ok := strings.CutSuffix(text, mark); ok {
			text = s
			break
		}
	}
	words := strings.Fields(strings.ToLower(text))
	english := strings.TrimPrefix(strings.Join(words, " "), "please ")
	forms := listForms()
	return forms[english] || forms[strings.Join(words, "")]
}

var listForms = sync.OnceValue(func() map[string]bool {
	forms := map[string]bool{}
	for _, question := range []string{"what do you remember", "what have you remembered", "what have you saved"} {
		forms[question], forms[question+" about me"] = true, true
	}
	for _, question := range []string{"what do you know about me", "what is in your memory", "what's in your memory"} {
		forms[question] = true
	}
	objects := []string{"what you remember", "what you remember about me", "what you have remembered", "what you've remembered",
		"what you have saved", "what you've saved", "what you know about me", "everything you remember",
		"everything you remember about me", "your memory", "your memories", "all you remember", "all you remember about me",
		"all that you remember", "all you have remembered", "all you've remembered", "all you have saved", "all you've saved",
		"all your memories", "all of your memories"}
	for _, asker := range []string{"", "can you ", "could you ", "would you ", "will you ", "can you please ", "could you please "} {
		for _, verb := range []string{"show me", "show", "list", "tell me"} {
			for _, object := range objects {
				forms[asker+verb+" "+object] = true
			}
		}
	}
	var korean []string
	for _, about := range []string{"", "나에대해", "나에대해서", "나에관해", "나에관해서"} {
		for _, what := range []string{"뭘", "뭐", "무엇을", "뭐를", "어떤걸", "어떤것을"} {
			for _, verb := range []string{"기억해", "기억해요", "기억하니", "기억하나요", "기억하고있어", "기억하고있어요", "기억하고있니", "기억하고있나요"} {
				korean = append(korean, about+what+verb)
			}
			if about == "" {
				continue
			}
			for _, verb := range []string{"알아", "알아요", "알고있어", "알고있어요"} {
				korean = append(korean, about+what+verb)
			}
		}
	}
	subjects := []string{"기억하는거", "기억하는것", "기억한거", "기억한것", "기억하고있는거", "기억하고있는것", "기억하는내용", "기억한내용",
		"나에대해기억하는거", "나에대해기억하는것", "나에대해기억한거", "나에대해기억한것", "기억목록", "기억", "내기억", "나에대한기억", "저장한기억",
		"뭘기억하는지", "뭘기억하고있는지", "뭐기억하는지", "무엇을기억하는지"}
	for _, subject := range subjects {
		if s, ok := strings.CutSuffix(subject, "거"); ok {
			subjects = append(subjects, s+"걸")
		}
	}
	for _, subject := range subjects {
		for _, particle := range []string{"", "을", "를", "좀", "을좀", "를좀"} {
			for _, all := range []string{"", "다", "전부", "모두", "전부다"} {
				for _, verb := range []string{"보여줘", "보여주세요", "보여줄래", "보여줄래요", "보여줘봐", "알려줘", "알려주세요", "알려줄래", "알려줄래요"} {
					korean = append(korean, subject+particle+all+verb)
				}
			}
		}
	}
	for _, address := range []string{"", "너", "넌", "너는"} {
		for _, form := range korean {
			forms[address+form] = true
		}
	}
	return forms
})
