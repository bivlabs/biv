package agent

import (
	"regexp"
	"strings"
)

var claimPatterns = []struct {
	claim   string
	pattern *regexp.Regexp
}{
	{"test", regexp.MustCompile(`(?i)\b(?:unit |integration )?tests? (?:now |all |still )?(?:pass(?:es|ed)?|succeed(?:s|ed)?|are green)\b|\btest suite (?:pass(?:es|ed)?|is green)\b`)},
	{"test", regexp.MustCompile(`테스트(?:가|를|는|도|들이|들은)?\s*(?:모두\s*|전부\s*)?(?:통과|성공)`)},
	{"build", regexp.MustCompile(`(?i)\bbuild (?:now )?(?:succeed(?:s|ed)?|pass(?:es|ed)?|is (?:green|clean))\b|\b(?:builds|compiles) (?:cleanly|successfully)\b`)},
	{"build", regexp.MustCompile(`빌드(?:가|는|도)?\s*(?:모두\s*)?(?:성공|통과)`)},
	{"lint", regexp.MustCompile(`(?i)\b(?:lint(?:er|ing)?|vet) (?:now )?(?:pass(?:es|ed)?|is clean)\b`)},
	{"lint", regexp.MustCompile(`(?:린트|lint)(?:가|는|도)?\s*(?:통과|깨끗)`)},
	{"typecheck", regexp.MustCompile(`(?i)\btype ?check(?:s|ing)? (?:now )?(?:pass(?:es|ed)?|is clean)\b`)},
	{"typecheck", regexp.MustCompile(`타입\s*(?:체크|검사)(?:가|는|도)?\s*(?:통과|성공)`)},
	{"check", regexp.MustCompile(`(?i)\b(?:all )?checks (?:pass(?:ed)?|are green)\b`)},
	{"check", regexp.MustCompile(`검증했|검증(?:을)?\s*(?:마쳤|완료)`)},
}

var (
	claimObject         = regexp.MustCompile(`(?i)^\s+(?:a|an|the|it|its|this|that|these|those|through|to|in|into|over|by)\b`)
	claimHedgeBefore    = regexp.MustCompile(`(?i)\b(?:not|no|never|cannot|can't|couldn't|didn't|don't|doesn't|won't|wasn't|haven't|hasn't|unable|without)\b`)
	claimCondition      = regexp.MustCompile(`(?i)\b(?:if|once|until|unless|when|after|should|would|will|whether)\b`)
	claimHedgeAfter     = regexp.MustCompile(`(?i)\bnot\b|n't\b|않|못|실패|여부|아직|하면|되면|예정|필요|지\s*(?:마세요|마십시오|말(?:아|고|라))`)
	claimClauseBoundary = regexp.MustCompile(`(?i);|\bbut\b|하지만|그러나|반면|다만|지만`)
)

func AuditClaims(answer string, evidence map[string]bool) []AuditFinding {
	text := withoutCodeFences(answer)
	var findings []AuditFinding
	seen := map[string]bool{}
	for _, claim := range claimPatterns {
		if seen[claim.claim] {
			continue
		}
		for _, match := range claim.pattern.FindAllStringIndex(text, -1) {
			start := strings.LastIndexAny(text[:match[0]], ".!?\n") + 1
			end := len(text)
			if offset := strings.IndexAny(text[match[1]:], ".!?\n"); offset >= 0 {
				end = match[1] + offset
				if text[end] == '?' {
					continue
				}
			}
			before, after := text[start:match[0]], text[match[1]:end]
			if bounds := claimClauseBoundary.FindAllStringIndex(before, -1); len(bounds) > 0 {
				before = before[bounds[len(bounds)-1][1]:]
			}
			if bound := claimClauseBoundary.FindStringIndex(after); bound != nil {
				after = after[:bound[0]]
			}
			if claimCondition.MatchString(text[start:match[0]]) || claimHedgeBefore.MatchString(before) || claimHedgeAfter.MatchString(after) ||
				claim.claim != "check" && claimObject.MatchString(after) {
				continue
			}
			seen[claim.claim] = true
			if evidence[claim.claim] || claim.claim == "check" && len(evidence) > 0 {
				break
			}
			reason := "claims " + claim.claim + "s pass, but no " + claim.claim + " command passed in this run"
			if claim.claim == "check" {
				reason = "claims verification, but no test, build, lint or typecheck command passed in this run"
			}
			findings = append(findings, AuditFinding{Kind: "unbacked_claim", Claim: claim.claim,
				Text: clip(strings.TrimSpace(text[start:end])), Reason: reason})
			break
		}
	}
	return findings
}

func withoutCodeFences(text string) string {
	var kept []string
	fenced := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
			continue
		}
		if !fenced {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}
