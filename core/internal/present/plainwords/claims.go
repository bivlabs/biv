package plainwords

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type edit struct {
	start, end int
	text       string
}

type claimKind uint8

const (
	locationClaim claimKind = 1 << iota
	lossClaim
	reopenClaim
)

var dataSubject = regexp.MustCompile(`(?i)\b(data|information|values?|entr(?:y|ies)|records?|inputs?|notes?|answers?|changes|preferences|it|them)\b|데이터|정보|입력(?:한|값| 내용)|기록|항목|내용|값|메모|응답`)

const dataObject = `(?:(?:your|the|these|those|my|entered|user|input)\s+){0,3}(?:data|information|values?|entr(?:y|ies)|records?|inputs?|notes?|answers?|changes|preferences|it|them)`
const locative = `\s+(?:(?:only|directly|securely|automatically|permanently)\s+)*(?:in|on|inside|within|locally|remotely)\b`

var locationRelation = regexp.MustCompile(`(?i)\b(?:stored|saved|kept|remains?|stays?|lives?|resides?|retained|persists?)` + locative +
	`|\b(?:stores?|saves?|keeps?|holds?|retains?)\s+` + dataObject + locative +
	`|\b(?:browser|device|computer|cloud|localstorage|database|disk|server)\s+(?:stores|keeps|holds|saves)\s+` + dataObject + `\b` +
	`|\b(?:data|entries|values?|notes?)\s+(?:are|is)\s+(?:in|on)\b` +
	`|(?:에(?:서|만|도)?|안에|내부에|로컬로)\s*(?:(?:자동으로|계속|안전하게|데이터를|입력값이|내용이)\s*)*(?:저장|보관|남아|남습|기록)|(?:저장|보관)\s*(?:위치|장소|공간)(?:는|은)|(?:브라우저|기기|컴퓨터|서버)(?:가|는|에서)\s*[^.!?\n]{0,30}(?:저장|보관)`)
var lossRelation = regexp.MustCompile(`(?i)\b(?:erases|loses|you (?:will )?lose|lost|disappear[s]?|wipes|deletes|removes|clears|gone|(?:will|would|can) (?:erase|wipe|delete|remove|clear)|(?:be|are|is|get) (?:erased|deleted|removed|cleared))\b|지워(?:져|집|질)|삭제(?:돼|되|됩)|잃(?:어|게)|사라|없어`)
var lossCondition = regexp.MustCompile(`(?i)\b(?:if|when|unless|after|by|upon|clearing|deleting|removing|closing|resetting|uninstalling|switching|changing)\b|(?:면|때|하면|한 뒤|한 후|하는 경우)`)
var reopening = regexp.MustCompile(`(?i)\b(?:re-?open(?:ed|ing)?|open(?:ed|ing)?[^.!?\n]{0,25}again|reload(?:ed|ing)?)\b|다시\s*(?:열|켜|접속)|재접속|새로\s*고침`)
var retention = regexp.MustCompile(`(?i)\b(?:still|remain[s]?|survive[sd]?|persist[s]?|retain(?:ed|s)?|kept|(?:be|are|was|were) (?:there|available)|gone|lost)\b|그대로|남아|남아요|유지|사라|보여|있어요`)
var uncertainty = regexp.MustCompile(`(?i)\b(?:don't know|do not know|couldn't verify|cannot verify|not sure|haven't checked)\b|확인하지 못|확인할 수 없|알 수 없|모르겠`)

func claims(s string) claimKind {
	s = strings.TrimSpace(s)
	if strings.HasSuffix(s, "?") || strings.HasSuffix(s, "？") || uncertainty.MatchString(s) || !dataSubject.MatchString(s) {
		return 0
	}
	var k claimKind
	if locationRelation.MatchString(s) {
		k |= locationClaim
	}
	if lossCondition.MatchString(s) && lossRelation.MatchString(s) {
		k |= lossClaim
	}
	if reopening.MatchString(s) && retention.MatchString(s) {
		k |= reopenClaim
	}
	return k
}

func (k claimKind) evidence(f Facts, ko bool) string {
	if k&locationClaim == 0 {
		f.Storage = Observed{}
	}
	if k&lossClaim == 0 {
		f.Loss = Observed{}
	}
	if k&reopenClaim == 0 {
		f.Reopen = Observed{}
	}
	return strings.Join(f.sentences(ko), " ")
}

func (p Policy) claimEdits(text string, f Facts, ko bool) []edit {
	masked := []byte(text)
	for _, span := range p.literals(text) {
		start, end := span[0], span[1]
		if end > start && strings.ContainsRune(".!?", rune(text[end-1])) {
			end--
		}
		for i := start; i < end; i++ {
			masked[i] = '~'
		}
	}
	var edits []edit
	start := 0
	visit := func(end int) {
		if k := claims(string(masked[start:end])); k != 0 {
			body := text[start:end]
			leading := len(body) - len(strings.TrimLeftFunc(body, unicode.IsSpace))
			e := edit{start + leading, end, k.evidence(f, ko)}
			if e.text == "" {
				e.start = start
			}
			edits = append(edits, e)
		}
		start = end
	}
	s := string(masked)
	for i, r := range s {
		if i < start {
			continue
		}
		n := i + utf8.RuneLen(r)
		switch r {
		case '\n':
			visit(i)
		case '。', '！', '？':
			visit(n)
		case '.', '!', '?':
			next, _ := utf8.DecodeRuneInString(s[n:])
			if n == len(s) || unicode.IsSpace(next) {
				visit(n)
			}
		}
	}
	visit(len(s))
	prefix := 0
	for i := range edits {
		e := &edits[i]
		if e.start != prefix || e.text != "" {
			break
		}
		prefix = e.end
		if i+1 < len(edits) && edits[i+1].start == prefix && edits[i+1].text == "" {
			continue
		}
		for e.end < len(text) && (text[e.end] == ' ' || text[e.end] == '\t' || text[e.end] == '\r' || text[e.end] == '\n') {
			e.end++
		}
		break
	}
	return edits
}

func (p Policy) AboutPersistence(text string) bool {
	return len(p.claimEdits(text, Unknown(), p.Korean)) != 0
}
