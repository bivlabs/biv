package toolwords

import (
	"strings"

	p "github.com/bivlabs/biv/core/protocol"
)

var phrases, toolTails = table()

func table() (map[string]string, map[string]bool) {
	out := map[string]string{}
	add := func(group string, forms ...[]string) {
		for _, list := range forms {
			for _, f := range list {
				out[strings.NewReplacer(" ", "", "'", "").Replace(f)] = group
			}
		}
	}
	e := []string{"", "해", "해줘", "해 주세요", "해요", "하자", "해 봐", "해 줄래", "하세요", "진행해", "진행해 줘", "작업해", "작업해 줘"}
	e = append(e, join([]string{"좀"}, e[1:])...)
	n := []string{"마", "마요", "마세요", "말아", "말아 줘", "말아요", "말아 주세요", "말자"}
	not := func(stems ...string) []string { return join(join(stems, []string{"지", "지는"}), n) }
	enNot := []string{"don't", "do not", "please don't"}

	answer := []string{"답해 줘", "답해", "답해 주세요", "대답해 줘", "대답해", "대답해 주세요", "알려 줘"}
	add(noTools,
		[]string{"no tools", "without tools", "without any tools", "without using tools", "without using any tools", "use no tools",
			"answer without tools", "answer without using tools", "answer without any tools", "answer from what you know",
			"just answer from what you know", "answer from memory", "just answer from memory", "use nothing", "don't use anything"},
		join(enNot, []string{"use tools", "use any tools"}),
		join([]string{"도구 없이", "아무 도구 없이", "도구 안 쓰고", "도구 쓰지 말고", "도구는 쓰지 말고", "아무 도구도 쓰지 말고"}, append(e, answer...)),
		not("도구 쓰", "도구는 쓰", "도구 사용하", "아무 도구도 쓰"),
		join([]string{"아는 것만으로", "아는 걸로만", "아는 대로만", "찾아보지 말고"}, answer),
	)

	changeObjects := []string{"", "anything", "a thing", "any files", "any file", "the files", "the code", "any code", "my code", "my files"}
	readTail := []string{"read", "look", "read it", "look at it", "read the code", "look at the code", "read the files", "read files",
		"look around", "review", "review it", "review the code", "take a look", "have a look", "read through it", "look through it"}
	koStems := join([]string{"", "아무것도 ", "아무거나 ", "하나도 ", "파일은 ", "파일을 ", "파일도 ", "코드는 ", "코드를 ", "코드도 "},
		[]string{"바꾸", "고치", "수정하", "수정은 하", "건드리", "변경하", "손대", "편집하"})
	koRead := []string{"봐 줘", "봐", "봐 주세요", "봐만 줘", "봐만", "보기만 해", "보기만 해 줘", "읽어 줘", "읽어", "읽기만 해",
		"읽기만 해 줘", "확인만 해", "확인만 해 줘", "확인해 줘", "살펴봐", "살펴봐 줘", "검토해 줘", "검토만 해 줘", "분석해 줘",
		"설명해 줘", "알려 줘"}
	add(p.ToolGroupChanges,
		join(join(enNot, []string{"change", "edit", "modify", "touch"}), changeObjects),
		join(enNot, []string{"write anything", "make any changes", "make changes"}),
		[]string{"change nothing", "edit nothing", "touch nothing", "modify nothing", "make no changes", "make no edits", "no changes",
			"no edits", "without changing anything", "without changing a thing", "without editing anything", "without touching anything",
			"without making changes", "without making any changes", "read only", "read-only", "look only", "read only mode",
			"read-only mode", "in read-only mode", "stay read-only"},
		join([]string{"just", "only"}, readTail),
		join([]string{"읽기만", "보기만", "확인만", "살펴보기만", "검토만", "분석만", "조사만", "파악만", "읽기 전용으로"}, e),
		[]string{"봐만 줘", "봐만 주세요", "읽어만 줘", "읽어만 봐", "읽어만 봐 줘", "읽어만 주세요", "읽기 전용"},
		join(koStems, join([]string{"지"}, n)),
		join(koStems, []string{"지는 마", "지는 마세요", "지 않고", "지는 말고"}),
		join(join(koStems, []string{"지 말고", "지 않고"}), koRead),
		join([]string{"수정 없이", "변경 없이"}, append(append([]string{}, e...), koRead...)),
	)

	without := []string{"without", "with no"}
	add(p.ToolGroupBrowser,
		join(without, []string{"the browser", "a browser", "browser", "using the browser", "using a browser", "opening a browser",
			"opening the browser"}),
		join(enNot, []string{"use the browser", "use a browser", "use browser", "open the browser", "open a browser"}),
		[]string{"no browser", "skip the browser", "leave the browser out", "keep the browser out"},
		join([]string{"브라우저 없이", "브라우저 빼고", "브라우저는 빼고", "브라우저 안 쓰고", "브라우저는 안 쓰고", "브라우저 쓰지 말고",
			"브라우저는 쓰지 말고", "브라우저 열지 말고", "브라우저는 열지 말고", "브라우저 사용하지 말고"}, e),
		not("브라우저 쓰", "브라우저는 쓰", "브라우저를 쓰", "브라우저 열", "브라우저는 열", "브라우저를 열", "브라우저 사용하",
			"브라우저 띄우", "브라우저는 띄우"),
	)
	add(p.ToolGroupWeb,
		join(without, []string{"the internet", "internet", "the web", "web search", "searching the web", "going online",
			"network access", "the network"}),
		join(enNot, []string{"go online", "search the web", "search online", "use the internet", "use the web", "browse the web",
			"look anything up online"}),
		[]string{"no internet", "no web", "no web search", "stay offline", "offline only", "work offline", "offline"},
		join([]string{"인터넷 없이", "인터넷 빼고", "인터넷 안 쓰고", "인터넷 쓰지 말고", "인터넷은 쓰지 말고", "인터넷 검색 없이",
			"웹 검색 없이", "웹 없이", "오프라인으로", "인터넷 연결 없이", "네트워크 없이"}, e),
		not("인터넷 쓰", "인터넷은 쓰", "인터넷 사용하", "인터넷 검색하", "인터넷 검색은 하", "웹 검색하", "웹 검색은 하",
			"웹 쓰", "네트워크 쓰", "온라인 검색하"),
	)
	outside := []string{"outside services", "outside tools", "plugins", "extensions", "connected services", "external services",
		"external tools"}
	add(p.ToolGroupOutside,
		join(without, outside),
		join(join(enNot, []string{"use"}), outside),
		join([]string{"no"}, outside),
		join([]string{"외부 서비스 없이", "외부 도구 없이", "플러그인 없이", "확장 없이", "확장 기능 없이", "연결된 서비스 없이",
			"외부 서비스 빼고", "외부 서비스는 빼고", "플러그인 빼고", "외부 서비스 쓰지 말고", "플러그인 쓰지 말고"}, e),
		not("외부 서비스 쓰", "외부 서비스는 쓰", "외부 도구 쓰", "외부 도구는 쓰", "플러그인 쓰", "플러그인은 쓰",
			"확장 기능 쓰", "외부 서비스 사용하", "플러그인 사용하"),
	)

	tails := map[string]bool{}
	for _, t := range append(append(join([]string{"없이", "빼고", "는 빼고"}, e), not("쓰", "는 쓰", "를 쓰", " 쓰", "사용하")...),
		join([]string{"는 쓰지 말고", "쓰지 말고", "를 쓰지 말고"}, e)...) {
		tails[strings.ReplaceAll(t, " ", "")] = true
	}
	return out, tails
}

func join(heads, tails []string) []string {
	var out []string
	for _, h := range heads {
		for _, t := range tails {
			if h == "" || t == "" {
				out = append(out, h+t)
			} else {
				out = append(out, h+" "+t)
			}
		}
	}
	return out
}
