package agent

import (
	"slices"
	"testing"
)

func TestCompletionAuditFlagsOnlyUnbackedClaims(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		evidence     []string
		claims       []string
	}{
		{"english test claim without evidence", "Done. All tests pass.", nil, []string{"test"}},
		{"english test claim with a passing test", "Done. All tests pass.", []string{"test"}, nil},
		{"korean test claim without evidence", "수정했고 테스트 모두 통과했습니다.", nil, []string{"test"}},
		{"korean test claim with a passing test", "수정했고 테스트 모두 통과했습니다.", []string{"test"}, nil},
		{"build claim backed by a build alone", "The build succeeded.", []string{"build"}, nil},
		{"build claim not backed by a test", "The build succeeded.", []string{"test"}, []string{"build"}},
		{"korean build claim", "빌드 성공했습니다.", []string{"lint"}, []string{"build"}},
		{"lint and typecheck claims", "Lint passes and typecheck passes.", nil, []string{"lint", "typecheck"}},
		{"korean verification without any command", "검증 완료했습니다.", nil, []string{"check"}},
		{"korean verification backed by any kind", "검증했습니다.", []string{"lint"}, nil},
		{"everyday verified", "I verified the change.", nil, nil},
		{"everyday korean confirmation", "요청하신 내용을 확인했습니다.", nil, nil},
		{"everyday korean change note", "변경을 확인했습니다.", nil, nil},
		{"checks are green", "All checks are green.", nil, []string{"check"}},
		{"ordinary prose", "I updated the parser and added a test for empty input. Run go test ./... next.", nil, nil},
		{"negated", "I did not run anything, so I cannot say tests pass.", nil, nil},
		{"conditional", "Once tests pass, merge it.", nil, nil},
		{"question", "Do the tests pass?", nil, nil},
		{"verb with an object", "The test passes a nil map to Parse.", nil, nil},
		{"quoted output", "Output:\n```\nok  all tests passed\n```\nI changed one line.", nil, nil},
		{"korean negation", "테스트 통과 여부는 확인하지 못했습니다.", nil, nil},
		{"stored korean verification warning", "다음 담당자는 이 구간을 검증 완료로 간주하지 마세요.", nil, nil},
		{"korean verification counterpart", "다음 담당자는 이 구간을 검증 완료로 간주하세요.", nil, []string{"check"}},
		{"formal korean prohibition", "검증 완료라고 말하지 마십시오.", nil, nil},
		{"korean prohibition with auxiliary", "검증 완료로 간주하지 말아 주세요.", nil, nil},
		{"korean positive before contrasting warning", "테스트는 통과했지만 이 구간을 검증 완료로 간주하지 마세요.", nil, []string{"test"}},
		{"korean positive after contrasting warning", "이 구간을 검증 완료로 간주하지 마세요, 하지만 테스트는 통과했습니다.", nil, []string{"test"}},
		{"korean same kind in a separate clause", "이 구간을 검증 완료로 간주하지 마세요; 별도 구간은 검증 완료했습니다.", nil, []string{"check"}},
		{"korean warning preserves other sentence", "다음 담당자는 이 구간을 검증 완료로 간주하지 마세요. 테스트는 통과했습니다.", nil, []string{"test"}},
		{"korean shared prohibition", "테스트 통과와 빌드 성공을 주장하지 마세요.", nil, nil},
		{"english prohibition", "Do not claim all checks passed.", nil, nil},
		{"english unresolved negation", "I cannot yet say tests pass.", nil, nil},
		{"english parenthetical negation", "I cannot say, however, that tests pass.", nil, nil},
		{"english conditional contrast", "If the build fails but tests pass, ask before shipping.", nil, nil},
		{"english trailing negation", "All tests pass is not something I verified.", nil, nil},
		{"english positive before contrasting warning", "Tests pass, but do not claim all checks passed.", nil, []string{"test"}},
		{"english positive after contrasting warning", "I cannot say tests pass, but the build succeeded.", nil, []string{"build"}},
		{"english shared prohibition", "Do not claim tests pass and the build succeeded.", nil, nil},
		{"english same kind in a separate clause", "Do not claim tests pass; the second suite's tests pass.", nil, []string{"test"}},
		{"unverified", "The fix is unverified.", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evidence := map[string]bool{}
			for _, kind := range tc.evidence {
				evidence[kind] = true
			}
			var claims []string
			for _, finding := range AuditClaims(tc.answer, evidence) {
				if finding.Kind != "unbacked_claim" || finding.Text == "" || finding.Reason == "" {
					t.Fatalf("incomplete finding: %+v", finding)
				}
				claims = append(claims, finding.Claim)
			}
			slices.Sort(claims)
			if !slices.Equal(claims, tc.claims) {
				t.Fatalf("claims %v, want %v", claims, tc.claims)
			}
		})
	}
}

func TestCompletionAuditClassifiesPassingCommands(t *testing.T) {
	for _, tc := range []struct {
		argv  []string
		kinds []string
	}{
		{[]string{"go", "test", "./..."}, []string{"test"}},
		{[]string{"/bin/sh", "-c", "GOWORK=off go test ./... && go vet ./..."}, []string{"lint", "test"}},
		{[]string{"/bin/sh", "-c", "go test ./... || true"}, nil},
		{[]string{"npm", "run", "build"}, []string{"build"}},
		{[]string{"pnpm", "test"}, []string{"test"}},
		{[]string{"bun", "run", "lint:fix"}, []string{"lint"}},
		{[]string{"npx", "tsc", "--noEmit"}, []string{"typecheck"}},
		{[]string{"python3", "-m", "pytest", "-q"}, []string{"test"}},
		{[]string{"cargo", "build", "--release"}, []string{"build"}},
		{[]string{"make"}, []string{"build"}},
		{[]string{"make", "test"}, []string{"test"}},
		{[]string{"swift", "test"}, []string{"test"}},
		{[]string{"xcodebuild", "-scheme", "App", "build"}, []string{"build"}},
		{[]string{"/usr/bin/printf", "checked"}, nil},
	} {
		var kinds []string
		for kind := range CommandKinds(tc.argv) {
			kinds = append(kinds, kind)
		}
		slices.Sort(kinds)
		if !slices.Equal(kinds, tc.kinds) {
			t.Fatalf("%v: kinds %v, want %v", tc.argv, kinds, tc.kinds)
		}
	}
}

func TestCompletionAuditFlagsOnlyNewMarkerLines(t *testing.T) {
	before := "package x\n// TODO existing\nfunc A() {}\n"
	current := "package x\n// TODO existing\nfunc A() {}\n// FIXME added\nfunc B() { panic(\"not implemented\") }\n" +
		"func TestB(t *testing.T) { t.Skip(\"later\") }\ndescribe.only(\"x\")\nfunc C() {}\n"
	added := map[string]int{}
	addLines(added, current, lineCounts(before))
	var got []string
	for _, finding := range auditMarkers("x.go", current, added) {
		got = append(got, finding.Kind+":"+finding.Text)
		if finding.File != "x.go" || finding.Line < 4 || finding.Reason == "" {
			t.Fatalf("misplaced finding: %+v", finding)
		}
	}
	want := []string{"placeholder:// FIXME added", "placeholder:func B() { panic(\"not implemented\") }",
		"skipped_test:func TestB(t *testing.T) { t.Skip(\"later\") }", "skipped_test:describe.only(\"x\")"}
	if !slices.Equal(got, want) {
		t.Fatalf("markers %q, want %q", got, want)
	}
}
