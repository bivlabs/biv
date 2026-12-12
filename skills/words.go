package skills

import (
	"slices"
	"strings"
)

type Words struct {
	En, Ko string
	Names  []string
}

var words = map[string]Words{
	"backend-build": {"Building the server side", "서버와 데이터 만들기",
		[]string{"backend", "server", "api", "database", "백엔드", "서버", "데이터베이스"}},
	"bug-hunt": {"Finding and fixing bugs", "오류 찾아 고치기",
		[]string{"bug", "debug", "버그", "디버그", "디버깅", "오류 찾기"}},
	"case-study": {"Studying similar products", "비슷한 제품 살펴보기",
		[]string{"case study", "similar products", "사례", "사례 조사", "비슷한 제품", "경쟁 제품"}},
	"code-cleanup": {"Tidying existing code", "코드 정리하기",
		[]string{"cleanup", "clean up", "refactor", "refactoring", "리팩터링", "리팩토링", "코드 정리"}},
	"code-craft": {"Writing and editing code", "코드 짜고 고치기",
		[]string{"coding", "programming", "코딩", "프로그래밍", "코드 작성"}},
	"data-answer": {"Answering from your data", "내 데이터로 답하기",
		[]string{"data analysis", "spreadsheet", "csv", "데이터 분석", "스프레드시트", "통계"}},
	"design-research": {"Choosing a look", "디자인 방향 잡기",
		[]string{"design", "design research", "디자인", "디자인 방향", "디자인 조사", "레퍼런스"}},
	"git-ops": {"Version history with Git", "Git으로 기록 관리하기",
		[]string{"git", "깃", "commit", "커밋", "rebase", "리베이스"}},
	"idea-shape": {"Shaping an idea first", "아이디어 다듬기",
		[]string{"idea", "brief", "planning an idea", "아이디어", "기획", "브리프"}},
	"natural-writing": {"Writing naturally", "자연스러운 글쓰기",
		[]string{"writing", "translation", "translate", "글쓰기", "번역", "문장 다듬기"}},
	"office-make": {"Word, Excel, slides, PDFs", "워드·엑셀·발표·PDF 만들기",
		[]string{"slide", "presentation", "powerpoint", "ppt", "excel", "word file", "word document", "pdf", "hwp",
			"발표", "발표 자료", "슬라이드", "프레젠테이션", "파워포인트", "피피티", "엑셀", "워드", "한글 파일", "한글 문서"}},
	"page-build": {"Building web pages", "웹 페이지 만들기",
		[]string{"page", "web page", "landing page", "frontend", "페이지", "웹 페이지", "홈페이지", "프론트엔드"}},
	"page-check": {"Checking how a page looks", "화면 점검하기",
		[]string{"page check", "visual check", "화면 점검", "페이지 점검"}},
	"page-polish": {"Polishing a screen", "화면 다듬기",
		[]string{"polish", "polishing", "화면 다듬기", "디자인 다듬기"}},
	"quality-check": {"Reviewing finished work", "마친 작업 검토하기",
		[]string{"review", "code review", "리뷰", "코드 리뷰", "검토"}},
	"report-page": {"One-page tables & charts", "표와 차트 한 장 보고서",
		[]string{"report", "chart", "dashboard", "보고서", "리포트", "차트", "대시보드"}},
	"security-audit": {"Checking security", "보안 점검하기",
		[]string{"security", "security audit", "보안", "보안 점검"}},
	"source-guide": {"Looking up from sources", "자료 찾아 확인하기",
		[]string{"research", "sources", "documentation", "자료 조사", "출처", "리서치"}},
	"system-design": {"Planning the structure", "구조 설계하기",
		[]string{"architecture", "system design", "설계", "아키텍처", "구조 설계"}},
	"web-launch": {"Putting a site online", "사이트 올리기",
		[]string{"deploy", "launch", "publish", "hosting", "배포", "출시", "호스팅", "사이트 올리기"}},
}

func WordsFor(id string) (Words, bool) {
	w, ok := words[id]
	return w, ok
}

func Find(said string, catalog map[string]string) []string {
	key := wordsKey(said)
	if key == "" {
		return nil
	}
	var exact, held []string
	for id, name := range catalog {
		names := append([]string{id, name}, words[id].Names...)
		if slices.ContainsFunc(names, func(n string) bool { return wordsKey(n) == key }) {
			exact = append(exact, id)
		} else if slices.ContainsFunc(words[id].Names, func(n string) bool { return strings.Contains(key, wordsKey(n)) }) {
			held = append(held, id)
		}
	}
	found := held
	if len(exact) > 0 {
		found = exact
	}
	slices.Sort(found)
	return found
}

func wordsKey(s string) string {
	return strings.NewReplacer(" ", "", "-", "", "_", "", "'", "").Replace(strings.ToLower(s))
}
