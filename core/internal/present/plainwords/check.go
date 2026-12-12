package plainwords

import (
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const public = `API, CLI, SDK, URL, HTTP, HTTPS, localhost, port, server, 서버, terminal, 터미널, shell, command, 명령어, script,
스크립트, repository, repo, 레포, commit, 커밋, branch, 브랜치, merge, 머지, push, 푸시, deploy, 배포,
build, 빌드, compile, 컴파일, runtime, 런타임, framework, 프레임워크, library, 라이브러리, dependency, 의존성,
package, 패키지, npm, node, Node.js, JSON, HTML, CSS, JavaScript, DOM, localStorage, 로컬스토리지, cache, 캐시,
token, 토큰, endpoint, 엔드포인트, directory, 디렉토리, path, config, 설정 파일, env, environment variable,
환경 변수, variable, 변수, function, 함수, tool call, 도구 호출, thread, 스레드, turn, 턴, agent, 에이전트, engine,
엔진, model, 모델, prompt, 프롬프트, context, 컨텍스트, sandbox, 샌드박스, Git, diff`

var terms = func() *regexp.Regexp {
	words := strings.Split(public, ",")
	for i := range words {
		words[i] = regexp.QuoteMeta(strings.TrimSpace(words[i]))
	}
	sort.Slice(words, func(i, j int) bool { return len(words[i]) > len(words[j]) })
	return regexp.MustCompile("(?i:" + strings.Join(words, "|") + ")")
}()

var particles = regexp.MustCompile(`^(은|는|이|가|을|를|에|에서|으로|로|와|과|의|도|만|까지|부터|이나|나|랑|이랑|에게|한테|처럼|보다){0,2}$`)

var literal = regexp.MustCompile("(?ms:```.*?(?:```|\\z)|~~~.*?(?:~~~|\\z))|`[^`\\n]+`|(?m:^[ \\t]*>[^\\n]*)|“[^”\\n]+”|‘[^’\\n]+’|\"[^\"\\n]+\"|(?:https?://|(?:\\.\\.?/|~/|/|[\\pL\\pN_-]+/))[^\\s<>`\"']+")

type Vocabulary map[string]bool

func word(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }

type hit struct {
	start, end int
	id         string
}

func matches(text string) []hit {
	var out []hit
	for _, pos := range terms.FindAllStringIndex(text, -1) {
		left, _ := utf8.DecodeLastRuneInString(text[:pos[0]])
		right, _ := utf8.DecodeRuneInString(text[pos[1]:])
		if word(left) {
			continue
		}
		id := strings.ToLower(text[pos[0]:pos[1]])
		if word(right) {
			first, _ := utf8.DecodeRuneInString(id)
			end := strings.IndexFunc(text[pos[1]:], func(r rune) bool { return !word(r) })
			if end < 0 {
				end = len(text) - pos[1]
			}
			if !unicode.Is(unicode.Hangul, first) || !particles.MatchString(text[pos[1]:pos[1]+end]) {
				continue
			}
		}
		out = append(out, hit{pos[0], pos[1], id})
	}
	return out
}

func (v Vocabulary) Learn(personText string) {
	for _, h := range matches(personText) {
		v[h.id] = true
	}
}

var definition = regexp.MustCompile(`(?i)^(?:[ \t]+(?:means|refers to|is short for|is an?|here means)[ \t]+|[ \t]*,[ \t]*(?:that is,?|meaning|an?|즉)[ \t]+|[ \t]*[(—][ \t]*)([^.!?;:\n),]+)`)
var koreanDefinition = regexp.MustCompile(`^(?:은|는|이|가)[ \t]+([^.!?;:\n]+?)(?:라는 뜻|을 뜻|를 뜻|을 말해|를 말해)`)

func explained(text string, h hit) bool {
	tail := text[h.end:]
	m := definition.FindStringSubmatch(tail)
	if len(m) == 0 {
		m = koreanDefinition.FindStringSubmatch(tail)
	}
	if len(m) != 0 && len(strings.Fields(m[1])) >= 2 && len(matches(m[1])) == 0 {
		return true
	}
	return false
}

type Policy struct {
	Person Vocabulary
	Files  map[string]bool
	Korean bool
	Labels [][2]int
}

func (p *Policy) Artifact(name string) {
	if name == "" {
		return
	}
	if p.Files == nil {
		p.Files = map[string]bool{}
	}
	p.Files[name], p.Files[path.Base(name)] = true, true
}

func (p Policy) literals(text string) [][2]int {
	spans := slices.Clone(p.Labels)
	open := -1
	for i, r := range text {
		switch r {
		case '\n':
			open = -1
		case '\'':
			left, _ := utf8.DecodeLastRuneInString(text[:i])
			right, _ := utf8.DecodeRuneInString(text[i+1:])
			if open >= 0 && !word(right) {
				spans = append(spans, [2]int{open, i + 1})
				open = -1
			} else if open < 0 && !word(left) && !unicode.IsSpace(right) {
				open = i
			}
		}
	}
	for _, pos := range literal.FindAllStringIndex(text, -1) {
		spans = append(spans, [2]int{pos[0], pos[1]})
	}
	for file := range p.Files {
		if file == "" {
			continue
		}
		for off := 0; off < len(text); {
			i := strings.Index(text[off:], file)
			if i < 0 {
				break
			}
			start := off + i
			off = start + len(file)
			left, _ := utf8.DecodeLastRuneInString(text[:start])
			right, _ := utf8.DecodeRuneInString(text[off:])
			if !word(left) && !word(right) {
				spans = append(spans, [2]int{start, off})
			}
		}
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i][0] < spans[j][0] })
	out := spans[:0]
	for _, s := range spans {
		if len(out) > 0 && s[0] < out[len(out)-1][1] {
			out[len(out)-1][1] = max(out[len(out)-1][1], s[1])
			continue
		}
		out = append(out, s)
	}
	return out
}

func (p Policy) findings(text string) []hit {
	literals := p.literals(text)
	var out []hit
	i := 0
	for _, h := range matches(text) {
		for i < len(literals) && literals[i][1] <= h.start {
			i++
		}
		if i < len(literals) && literals[i][0] <= h.start || p.Person[h.id] || explained(text, h) {
			continue
		}
		out = append(out, h)
	}
	return out
}

func (p Policy) Excerpts(text string) map[string]string {
	out := map[string]string{}
	literals := p.literals(text)
	i, left := 0, 0
	for _, h := range p.findings(text) {
		for i < len(literals) && literals[i][1] <= h.start {
			left = literals[i][1]
			i++
		}
		if _, ok := out[h.id]; ok {
			continue
		}
		right := len(text)
		if i < len(literals) {
			right = literals[i][0]
		}
		start, end := h.start, h.end
		for n := 0; n < 48 && start > left; n++ {
			_, size := utf8.DecodeLastRuneInString(text[left:start])
			start -= size
		}
		for n := 0; n < 48 && end < right; n++ {
			_, size := utf8.DecodeRuneInString(text[end:right])
			end += size
		}
		out[h.id] = text[start:end]
	}
	return out
}
