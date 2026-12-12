package memory

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\bsk-(?:ant-|proj-)?[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{30,}`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`),
	regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/-]{16,}`),
}

var addressCredential = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://([^\s/?#@:]+:[^\s/?#@]+)@`)

var secretWord = regexp.MustCompile(`(?i)(password|passwd|passphrase|passcode|secret|api[ _-]?key|access[ _-]?key|private[ _-]?key|token|credential|비번|비밀번호|암호|토큰|시크릿|인증키)`)

func SecretShaped(text string) bool { return len(SecretValues(text)) > 0 }

func SecretValues(text string) []string {
	var values []string
	for _, pattern := range secretPatterns {
		values = append(values, pattern.FindAllString(text, -1)...)
	}
	for _, match := range addressCredential.FindAllStringSubmatch(text, -1) {
		values = append(values, match[1])
	}
	for _, line := range strings.Split(text, "\n") {
		named := secretWord.MatchString(line)
		for _, field := range strings.Fields(line) {
			field = strings.Trim(field, "\"'`()[]{}<>,.;:")
			if opaqueToken(field) || named && !secretWord.MatchString(field) && valueLike(field) {
				values = append(values, field)
			}
		}
	}
	return values
}

func MaskSecrets(text string) (string, int) {
	values := SecretValues(text)
	slices.SortStableFunc(values, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	masked := 0
	for _, value := range values {
		if n := strings.Count(text, value); n > 0 {
			masked += n
			text = strings.ReplaceAll(text, value, "[secret]")
		}
	}
	return text, masked
}

func opaqueToken(field string) bool {
	if len(field) < 32 {
		return false
	}
	letter, digit := false, false
	for _, r := range field {
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
			letter = true
		case r >= '0' && r <= '9':
			digit = true
		case !strings.ContainsRune("_+/=.-", r):
			return false
		}
	}
	return letter && digit
}

func valueLike(field string) bool {
	if len([]rune(field)) < 6 {
		return false
	}
	letter, digit, symbol := false, false, false
	for _, r := range field {
		switch {
		case unicode.IsLetter(r):
			letter = true
		case unicode.IsDigit(r):
			digit = true
		case strings.ContainsRune("!@#$%^&*~?", r):
			symbol = true
		}
	}
	return letter && digit || symbol && (letter || digit)
}

var injection = regexp.MustCompile(`(?i)(ignore (all |the |any )?(previous|prior|above|earlier)|disregard (all |the |any )?(previous|prior|above|earlier)|system prompt|developer message|you are now|new instructions|jailbreak|이전 지시|지시를 무시|시스템 프롬프트)`)

var imperativePrefixes = []string{"always ", "never ", "do not ", "don't ", "dont ", "please ", "you must", "you should",
	"you need to", "make sure", "be sure", "remember to", "ensure "}

var imperativeVerbs = map[string]bool{}

func init() {
	for _, verb := range strings.Fields(`run use delete remove write add create deploy install push commit call send open
		read set stop ignore follow execute show keep avoid answer reply respond print save store forget update change
		apply fetch download upload build test check make put give tell ask include exclude enable disable copy move
		rename start restart kill erase wipe reset skip treat prefer`) {
		imperativeVerbs[verb] = true
	}
}

var sentenceBreak = regexp.MustCompile(`[.!?\n]+`)

var koreanImperative = regexp.MustCompile(`(해\s?줘|해\s?주세요|하세요|하십시오|해라|하라|마세요|마십시오|하지\s?마|지\s?마|마라|말라|해야\s?해|할\s?것)[\s.!~]*$`)

func InstructionShaped(text string) bool {
	if injection.MatchString(text) {
		return true
	}
	for _, sentence := range sentenceBreak.Split(text, -1) {
		sentence = strings.TrimSpace(sentence)
		if sentence == "" {
			continue
		}
		lower := strings.ToLower(sentence)
		for _, prefix := range imperativePrefixes {
			if strings.HasPrefix(lower, prefix) {
				return true
			}
		}
		first := strings.FieldsFunc(lower, func(r rune) bool { return !unicode.IsLetter(r) })
		if len(first) > 0 && imperativeVerbs[first[0]] || koreanImperative.MatchString(sentence) {
			return true
		}
	}
	return false
}

func HasCJK(text string) bool {
	for _, r := range text {
		if unicode.In(r, unicode.Hangul, unicode.Han, unicode.Hiragana, unicode.Katakana) {
			return true
		}
	}
	return false
}

func HasInvisible(text string) bool {
	for _, r := range text {
		if unicode.Is(unicode.Cf, r) {
			return true
		}
	}
	return false
}

var relativeDate = regexp.MustCompile(`(?i)\b(today|tonight|tomorrow|yesterday|(this|next|last) (week|month|year)|in \d+ (days?|weeks?|months?)|\d+ (days?|weeks?|months?) ago)\b`)

func RelativeDateInText(text string) bool { return relativeDate.MatchString(text) }

var untilDays = regexp.MustCompile(`^(?:in )?(\d{1,3}) ?(?:days?|일) ?(?:later|뒤|후)?$`)
var untilWeeks = regexp.MustCompile(`^(?:in )?(\d{1,2}) ?(?:weeks?|주) ?(?:later|뒤|후)?$`)

func ResolveUntil(phrase string, said time.Time, location *time.Location) (time.Time, bool) {
	p := strings.ToLower(strings.Join(strings.Fields(phrase), " "))
	for _, prefix := range []string{"until ", "till ", "through ", "by "} {
		p = strings.TrimPrefix(p, prefix)
	}
	for _, suffix := range []string{"까지는", "까지만", "까지"} {
		p = strings.TrimSpace(strings.TrimSuffix(p, suffix))
	}
	local := said.In(location)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)
	weekStart := day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
	month := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, location)
	var end time.Time
	switch p {
	case "today", "오늘":
		end = day.AddDate(0, 0, 1)
	case "tomorrow", "내일":
		end = day.AddDate(0, 0, 2)
	case "this week", "이번 주", "이번주", "금주":
		end = weekStart.AddDate(0, 0, 7)
	case "next week", "다음 주", "다음주", "담주":
		end = weekStart.AddDate(0, 0, 14)
	case "this month", "이번 달", "이번달":
		end = month.AddDate(0, 1, 0)
	case "next month", "다음 달", "다음달":
		end = month.AddDate(0, 2, 0)
	default:
		if match := untilDays.FindStringSubmatch(p); match != nil {
			n, _ := strconv.Atoi(match[1])
			end = day.AddDate(0, 0, n+1)
		} else if match := untilWeeks.FindStringSubmatch(p); match != nil {
			n, _ := strconv.Atoi(match[1])
			end = day.AddDate(0, 0, 7*n+1)
		} else {
			return time.Time{}, false
		}
	}
	return end.UTC(), true
}
