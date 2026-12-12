package parts

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func sampleBriefRows(lang string) []BriefRow {
	if lang == "ko" {
		return []BriefRow{
			{Label: "만들 것", Value: "가게 책 목록을 보여 주는 페이지"},
			{Label: "쓸 사람", Value: "가게 손님"},
			{Label: "이렇게 확인해요", Value: "페이지가 열려요 · 모든 책이 보여요"},
			{Label: "다음으로 미룬 것", Value: "휴대폰 화면"},
			{Label: "정해 주신 것", Value: "보는 사람: 나만"},
			{Label: "제가 정한 것", Value: "한 페이지, 제목 순"},
		}
	}
	return []BriefRow{
		{Label: "What I'll make", Value: "A page that lists the books in my shop"},
		{Label: "Who it's for", Value: "My customers"},
		{Label: "Done when", Value: "The page opens · The list shows every book"},
		{Label: "Left for later", Value: "Phone view"},
		{Label: "What you chose", Value: "Audience: Just me"},
		{Label: "What I decided", Value: "One page, sorted by title"},
	}
}

func sampleLongGoalBriefRows(lang string) []BriefRow {
	rows := append([]BriefRow(nil), sampleBriefRows(lang)...)
	if lang == "ko" {
		rows[0].Value = "동네 서점에 들어온 신간과 추천 도서, 절판 안내, 계절별 서가 묶음까지 한 화면에서 제목과 저자 이름으로 바로 찾고 책 소개와 재고 상태를 차분하게 살펴볼 수 있는 가게 책 목록 페이지를 만들어요"
		return rows
	}
	rows[0].Value = "A neighborhood bookshop catalog page where visitors can browse new arrivals, staff picks, seasonal shelves, and stock notes in one calm view, search instantly by title or author, and inspect each book summary without losing their place"
	return rows
}

type maxWayFixture struct {
	rows        []BriefRow
	recApproach string
	recTradeOff string
	recWhy      string
	alt1App     string
	alt1Trade   string
	alt2App     string
	alt2Trade   string
}

func sampleMaxWaysBriefRows(lang string) maxWayFixture {
	if lang == "ko" {
		recApp := "정적 HTML 한 파일에 가게 책 목록과 빠른 검색 기능을 함께 담아 서버 없이 어떤 브라우저에서도 곧바로 열리고 오프라인에서도 안정적으로 동작하게 만들기"
		recTrade := "새 책을 넣거나 재고를 고칠 때마다 목록 파일을 한 번 다시 만들어 올려야 해서 하루에도 수십 번씩 실시간으로 수량이 바뀌는 대형 매장에는 조금 번거로울 수 있지만 동네 서점처럼 하루 한 번 정리하는 곳에는 충분해요"
		recWhy := "별도 서버를 켜 두거나 정기적으로 관리할 필요가 없고 파일 하나만 열어도 바로 동작해서 처음 써 보는 가게 주인도 안심하고 오래 쓸 수 있으며, 나중에 온라인 주문이나 결제 기능을 붙이고 싶어질 때도 같은 책 목록 데이터를 그대로 옮겨 바로 이어 갈 수 있어서 지금 단계에 가장 잘 맞아요"
		alt1App := "작은 로컬 서버와 데이터베이스를 함께 띄워 직원 전용 화면에서 책 제목과 재고를 실시간으로 수정하고 저장하는 방식으로 책 목록 웹 앱을 따로 구성해서 만들기"
		alt1Trade := "책 정보를 바로바로 고쳐 반영할 수 있어 편리하지만 매장을 열 때마다 서버가 정상적으로 켜져 있는지 직접 챙겨야 하고 자료 백업과 업데이트도 꾸준히 신경 써야 해서 혼자 운영하는 작은 동네 가게에는 관리 부담이 조금 커질 수 있어요"
		alt2App := "외부 온라인 스프레드시트에 책 목록을 적어 두면 페이지가 열릴 때마다 최신 표를 읽어 와 자동으로 화면을 새로 그려 주는 연동형 책 목록 페이지로 구성해 만들기"
		alt2Trade := "익숙한 표 화면에서 여러 사람이 함께 편집하기 쉽다는 장점이 있지만 인터넷이 잠시라도 끊기면 목록을 불러올 수 없고 외부 서비스 권한 설정이나 공유 주소가 바뀌면 화면이 갑자기 비어 보일 위험도 늘 함께 감수해야 해요"
		return maxWayFixture{
			recApproach: recApp,
			recTradeOff: recTrade,
			recWhy:      recWhy,
			alt1App:     alt1App,
			alt1Trade:   alt1Trade,
			alt2App:     alt2App,
			alt2Trade:   alt2Trade,
			rows: []BriefRow{
				{Label: "만들 것", Value: "동네 서점 손님이 신간과 추천 도서, 분야별 서가와 재고 안내를 한눈에 살펴보고 제목과 저자로 바로 찾아볼 수 있는 가게 책 목록 페이지를 처음부터 끝까지 차분하게 만들어요"},
				{Label: "쓸 사람", Value: "동네 서점에 들르는 단골 손님과 처음 방문한 독자, 그리고 매일 아침 새로 들어온 책과 품절 여부를 정리해 올려 두는 서점 주인이 함께 써요"},
				{Label: "이렇게 확인해요", Value: "브라우저에서 페이지가 별도 설치 없이 곧바로 열려요 · 등록된 모든 책의 제목과 저자, 재고 상태가 빠짐없이 보여요 · 검색창에 제목 일부를 넣으면 맞는 책만 바로 추려져요"},
				{Label: "다음으로 미룬 것", Value: "손님이 휴대폰으로 바로 예약하고 문자로 알림을 받는 기능 · 온라인 카드 결제와 택배 배송 추적 화면"},
				{Label: "정해 주신 것", Value: "보는 사람: 서점을 찾는 모든 손님과 동네 이웃 · 화면 분위기: 종이 책장처럼 밝고 차분한 흰 바탕"},
				{Label: "제가 정한 것", Value: "한 화면에 모든 책을 제목 가나다 순으로 정리해 보여 줘요 · 품절된 책은 목록 아래로 내리지 않고 흐린 표시로만 구분해요"},
				{Label: "이렇게 만들어요", Value: fmt.Sprintf("%s (%s) · %s", recApp, recTrade, recWhy)},
				{Label: "다른 방법", Value: fmt.Sprintf("%s (%s) · %s (%s)", alt1App, alt1Trade, alt2App, alt2Trade)},
			},
		}
	}
	recApp := "Single static HTML file with built-in instant search that opens directly with zero server setup"
	recTrade := "You regenerate the page whenever stock changes, which is slightly manual for busy stores that update inventory every few minutes"
	recWhy := "Nothing needs to stay running in the background, the shop owner can open or back up one plain folder with confidence, and the same book list data carries cleanly into a live store later"
	alt1App := "Small local web server with a database and staff editor so stock counts save live in place"
	alt1Trade := "Instant edits from any counter screen, at the cost of keeping a server process running, backed up, and updated over time"
	alt2App := "Connected spreadsheet page that fetches the latest table whenever a visitor opens the catalog"
	alt2Trade := "Familiar table editing for multiple staff members, but the catalog goes blank offline or if external sheet permissions change"
	return maxWayFixture{
		recApproach: recApp,
		recTradeOff: recTrade,
		recWhy:      recWhy,
		alt1App:     alt1App,
		alt1Trade:   alt1Trade,
		alt2App:     alt2App,
		alt2Trade:   alt2Trade,
		rows: []BriefRow{
			{Label: "What I'll make", Value: "A neighborhood bookshop catalog page where visitors browse new arrivals, staff picks, and stock notes and filter by title or author in one calm screen"},
			{Label: "Who it's for", Value: "Regular neighborhood readers, first-time shop visitors looking up stock, and the shop owner updating the shelf list each morning"},
			{Label: "Done when", Value: "The page opens directly in a browser with no extra setup · Every book title, author, and stock badge renders cleanly · Typing part of a title filters immediately"},
			{Label: "Left for later", Value: "Phone reservation requests with text reminders · Online checkout and local delivery tracking"},
			{Label: "What you chose", Value: "Audience: Every shop visitor and local reader · Visual feel: Bright, calm paper-shelf layout"},
			{Label: "What I decided", Value: "Keep all titles on one page sorted alphabetically · Show out-of-stock titles with a quiet muted tag instead of hiding them"},
			{Label: "How I'll do it", Value: fmt.Sprintf("%s (%s) · %s", recApp, recTrade, recWhy)},
			{Label: "Other ways", Value: fmt.Sprintf("%s (%s) · %s (%s)", alt1App, alt1Trade, alt2App, alt2Trade)},
		},
	}
}

func renderBriefCheckCard(f Frame, lang string, briefRows []BriefRow, maxHeight int) (string, int) {
	words := QuestionWords(lang)
	title, badge, yes, write := "Did I get this right?", "Before starting", "Yes, go ahead", "Write your own..."
	if lang == "ko" {
		title, badge, yes, write = "제가 이해한 게 맞나요?", "시작 전 확인", "맞아요, 시작해 주세요", "직접 적기..."
	}
	w := f.Block - 4
	body := BriefCheckRows(f, briefRows, w)
	body = append(body, "")
	t := f.Theme
	selLine := t.Accent.Bold(true).Inherit(t.Sel).Render("▸ ● ") + t.Ink.Bold(true).Inherit(t.Sel).Render(yes)
	selPad := t.Sel.Render(strings.Repeat(" ", max(0, w-ansi.StringWidth(selLine))))
	opt2 := t.Ink.Inherit(t.Band).Render("  ○ " + write)
	body = append(body, selLine+selPad, opt2)

	hint := t.Pill(words.Select, true) + t.Dim.Inherit(t.Band).Render("  "+words.Move)
	rows, top := f.Card(title, badge, hint, body, len(body)-2, maxHeight, t.Accent)
	return strings.Join(rows, "\n"), top
}

func TestBriefCheckRowsBehavior(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			rows := sampleBriefRows(lang)
			var rawLines []string
			for _, r := range rows {
				rawLines = append(rawLines, r.Label+": "+r.Value)
			}
			parsed, ok := ParseBriefLines(strings.Join(rawLines, "\n"))
			if !ok || len(parsed) != len(rows) {
				t.Fatalf("ParseBriefLines ok=%v len=%d, want true %d", ok, len(parsed), len(rows))
			}
			for i := range rows {
				if parsed[i] != rows[i] {
					t.Errorf("row %d = %+v, want %+v", i, parsed[i], rows[i])
				}
			}

			if _, ok := ParseBriefLines("Just one line: with colon"); ok {
				t.Error("single line should not parse as brief check")
			}
			if _, ok := ParseBriefLines("First plain sentence.\nSecond plain sentence."); ok {
				t.Error("plain multi-line prompt should not parse as brief check")
			}

			f := Frame{Layout: Measure(80, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
			w := f.Block - 4
			rendered := BriefCheckRows(f, rows, w)
			joined := ansi.Strip(strings.Join(rendered, "\n"))
			if strings.Contains(joined, rows[4].Label+":") {
				t.Errorf("aligned layout kept redundant colon on %q:\n%s", rows[4].Label, joined)
			}
			for i, line := range rendered {
				plain := ansi.Strip(line)
				if n := ansi.StringWidth(plain); n > w {
					t.Errorf("row %d exceeds %d cells (%d): %q", i+1, w, n, plain)
				}
				if strings.HasSuffix(plain, " ") {
					t.Errorf("row %d has trailing space: %q", i+1, plain)
				}
			}

			longRows := append([]BriefRow(nil), rows...)
			longRows[2].Label = "How you'll know it's done"
			if lang == "ko" {
				longRows[2].Label = "다 됐는지 이렇게 확인해요"
			}
			fallback := BriefCheckRows(f, longRows, w)
			joinedFallback := ansi.Strip(strings.Join(fallback, "\n"))
			if !strings.Contains(joinedFallback, longRows[2].Label+": ") {
				t.Errorf("long-label fallback missing inline prefix:\n%s", joinedFallback)
			}
			for i, line := range fallback {
				if n := ansi.StringWidth(ansi.Strip(line)); n > w {
					t.Errorf("fallback row %d exceeds %d cells (%d): %q", i+1, w, n, ansi.Strip(line))
				}
			}
		})
	}
}

func TestBriefCheckMaxLengthWaysAndLongGoal(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			fx := sampleMaxWaysBriefRows(lang)
			if got := utf8.RuneCountInString(fx.recApproach); got < 80 {
				t.Fatalf("fixture recApproach = %d runes, want >= 80", got)
			}
			if got := utf8.RuneCountInString(fx.recTradeOff); got < 120 {
				t.Fatalf("fixture recTradeOff = %d runes, want >= 120", got)
			}
			if got := utf8.RuneCountInString(fx.recWhy); got < 160 {
				t.Fatalf("fixture recWhy = %d runes, want >= 160", got)
			}
			if got := utf8.RuneCountInString(fx.alt1App); got < 80 {
				t.Fatalf("fixture alt1App = %d runes, want >= 80", got)
			}
			if got := utf8.RuneCountInString(fx.alt1Trade); got < 120 {
				t.Fatalf("fixture alt1Trade = %d runes, want >= 120", got)
			}
			if got := utf8.RuneCountInString(fx.alt2App); got < 80 {
				t.Fatalf("fixture alt2App = %d runes, want >= 80", got)
			}
			if got := utf8.RuneCountInString(fx.alt2Trade); got < 120 {
				t.Fatalf("fixture alt2Trade = %d runes, want >= 120", got)
			}

			var rawLines []string
			for _, r := range fx.rows {
				rawLines = append(rawLines, r.Label+": "+r.Value)
			}
			parsed, ok := ParseBriefLines(strings.Join(rawLines, "\n"))
			if !ok || len(parsed) != len(fx.rows) {
				t.Fatalf("ParseBriefLines max ways ok=%v len=%d, want true %d", ok, len(parsed), len(fx.rows))
			}

			for _, width := range []int{64, 80} {
				f := Frame{Layout: Measure(width, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				bodyW := f.Block - 4
				rendered := BriefCheckRows(f, fx.rows, bodyW)
				if len(rendered) > 10 {
					t.Errorf("%dx24 max ways returned %d lines, want <= 10 so card fits with stage strip:\n%s",
						width, len(rendered), ansi.Strip(strings.Join(rendered, "\n")))
				}
				card, top := renderBriefCheckCard(f, lang, fx.rows, 17)
				plainCard := ansi.Strip(card)
				if top != 0 {
					t.Errorf("%dx24 max ways scrolled top=%d, want 0:\n%s", width, top, plainCard)
				}
				for _, r := range fx.rows {
					if !strings.Contains(plainCard, r.Label) {
						t.Errorf("%dx24 max ways missing label %q:\n%s", width, r.Label, plainCard)
					}
				}
				recWhyHead := string([]rune(fx.recWhy)[:6])
				alt2Head := string([]rune(fx.alt2App)[:6])
				if !strings.Contains(plainCard, "· "+recWhyHead) {
					t.Errorf("%dx24 max ways missing recommended reason prefix %q:\n%s", width, "· "+recWhyHead, plainCard)
				}
				if !strings.Contains(plainCard, "· "+alt2Head) {
					t.Errorf("%dx24 max ways missing second other way prefix %q:\n%s", width, "· "+alt2Head, plainCard)
				}
				for i, line := range rendered {
					plain := ansi.Strip(line)
					if n := ansi.StringWidth(plain); n > bodyW {
						t.Errorf("%dx24 row %d exceeds %d cells (%d): %q", width, i+1, bodyW, n, plain)
					}
					if strings.HasSuffix(plain, " ") {
						t.Errorf("%dx24 row %d has trailing space: %q", width, i+1, plain)
					}
					if !strings.HasSuffix(plain, "…") {
						t.Errorf("%dx24 cut max-length row %d should end with …: %q", width, i+1, plain)
					}
				}

				longGoal := sampleLongGoalBriefRows(lang)
				goalLines := BriefCheckRows(f, longGoal, bodyW)
				if len(goalLines) > 10 {
					t.Errorf("%dx24 long goal returned %d lines, want <= 10", width, len(goalLines))
				}
				goalCard, goalTop := renderBriefCheckCard(f, lang, longGoal, 17)
				plainGoal := ansi.Strip(goalCard)
				if goalTop != 0 {
					t.Errorf("%dx24 long goal scrolled top=%d, want 0:\n%s", width, goalTop, plainGoal)
				}
				for _, r := range longGoal {
					if !strings.Contains(plainGoal, r.Label) {
						t.Errorf("%dx24 long goal missing label %q:\n%s", width, r.Label, plainGoal)
					}
				}
				if len(goalLines) < 2 || !strings.HasSuffix(ansi.Strip(goalLines[1]), "…") {
					t.Errorf("%dx24 long goal expected 2-line goal ending with …, got:\n%s", width, ansi.Strip(strings.Join(goalLines[:min(2, len(goalLines))], "\n")))
				}
			}

			f64 := Frame{Layout: Measure(64, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
			medRows := []BriefRow{
				{Label: fx.rows[0].Label, Value: "Short goal"},
				{Label: fx.rows[7].Label, Value: "Local server (keep running) · Shared sheet (needs internet)"},
			}
			medOut := BriefCheckRows(f64, medRows, f64.Block-4)
			medPlain := ansi.Strip(strings.Join(medOut, "\n"))
			if len(medOut) != 3 || !strings.Contains(medPlain, "· Shared sheet (needs internet)") || strings.Contains(medPlain, "…") {
				t.Errorf("medium two-way split got %d lines:\n%s", len(medOut), medPlain)
			}

			fTall := Frame{Layout: Measure(80, 32), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
			tallOut := BriefCheckRows(fTall, fx.rows, fTall.Block-4)
			if len(tallOut) != len(fx.rows)*2 {
				t.Errorf("80x32 max ways returned %d lines, want %d (2 per row)", len(tallOut), len(fx.rows)*2)
			}

			inlineRows := append([]BriefRow(nil), fx.rows...)
			inlineRows[2].Label = "How you'll know it's done"
			if lang == "ko" {
				inlineRows[2].Label = "다 됐는지 이렇게 확인해요"
			}
			inlineOut := BriefCheckRows(f64, inlineRows, f64.Block-4)
			if len(inlineOut) > 10 {
				t.Errorf("64x24 inline max ways returned %d lines, want <= 10", len(inlineOut))
			}
			for i, line := range inlineOut {
				plain := ansi.Strip(line)
				if n := ansi.StringWidth(plain); n > f64.Block-4 {
					t.Errorf("64x24 inline row %d exceeds %d cells (%d): %q", i+1, f64.Block-4, n, plain)
				}
			}
		})
	}
}

func TestBriefCheckWaysGoldens(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")

	checkNoColorCard := func(t *testing.T, name, lang string, width int, rows []BriefRow) {
		t.Helper()
		f := Frame{Layout: Measure(width, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
		card, top := renderBriefCheckCard(f, lang, rows, 17)
		if top != 0 {
			t.Fatalf("%s scrolled top=%d, want 0:\n%s", name, top, ansi.Strip(card))
		}
		out := ansi.Strip(card)
		for i, row := range strings.Split(out, "\n") {
			if n := ansi.StringWidth(row); n > width {
				t.Errorf("row %d exceeds %d cells (%d): %q", i+1, width, n, row)
			}
			if strings.HasSuffix(row, " ") {
				t.Errorf("row %d has trailing space: %q", i+1, row)
			}
		}
		checkPartsGolden(t, name, out)
	}

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			maxRows := sampleMaxWaysBriefRows(lang).rows
			longGoal := sampleLongGoalBriefRows(lang)
			for _, width := range []int{64, 80} {
				waysName := fmt.Sprintf("brief-check-ways-%s-%dx24", lang, width)
				t.Run(waysName, func(t *testing.T) {
					checkNoColorCard(t, waysName, lang, width, maxRows)
				})
				goalName := fmt.Sprintf("brief-check-long-goal-%s-%dx24", lang, width)
				t.Run(goalName, func(t *testing.T) {
					checkNoColorCard(t, goalName, lang, width, longGoal)
				})
			}
		}
	})

	t.Run("styled", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		for _, tc := range []struct {
			lang, mode string
			dark       bool
		}{
			{"ko", "dark", true},
			{"ko", "light", false},
			{"en", "dark", true},
			{"en", "light", false},
		} {
			name := fmt.Sprintf("brief-check-ways-styled-%s-%s-80x24", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				t.Setenv("BIV_THEME", tc.mode)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				out, top := renderBriefCheckCard(f, tc.lang, sampleMaxWaysBriefRows(tc.lang).rows, 17)
				if top != 0 {
					t.Fatalf("%s scrolled top=%d, want 0", name, top)
				}
				if !strings.Contains(out, "\x1b[") {
					t.Fatal("styled brief-check ways card missing ANSI sequences")
				}
				for i, row := range strings.Split(out, "\n") {
					if n := ansi.StringWidth(row); n > 80 {
						t.Errorf("row %d exceeds 80 cells (%d): %q", i+1, n, ansi.Strip(row))
					}
				}
				checkPartsGolden(t, name, out)
			})
		}
	})
}

func TestBriefCheckGoldens(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")

	renderCard := func(f Frame, lang string) string {
		words := QuestionWords(lang)
		title, badge, yes, write := "Did I get this right?", "Before starting", "Yes, go ahead", "Write your own..."
		if lang == "ko" {
			title, badge, yes, write = "제가 이해한 게 맞나요?", "시작 전 확인", "맞아요, 시작해 주세요", "직접 적기..."
		}
		w := f.Block - 4
		body := BriefCheckRows(f, sampleBriefRows(lang), w)
		body = append(body, "")
		t := f.Theme
		selLine := t.Accent.Bold(true).Inherit(t.Sel).Render("▸ ● ") + t.Ink.Bold(true).Inherit(t.Sel).Render(yes)
		selPad := t.Sel.Render(strings.Repeat(" ", max(0, w-ansi.StringWidth(selLine))))
		opt2 := t.Ink.Inherit(t.Band).Render("  ○ " + write)
		body = append(body, selLine+selPad, opt2)

		hint := t.Pill(words.Select, true) + t.Dim.Inherit(t.Band).Render("  "+words.Move)
		rows, _ := f.Card(title, badge, hint, body, len(body)-2, 20, t.Accent)
		return strings.Join(rows, "\n")
	}

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			for _, w := range []int{64, 80, 120} {
				name := fmt.Sprintf("brief-check-part-%s-%d", lang, w)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					out := ansi.Strip(renderCard(f, lang))
					for i, row := range strings.Split(out, "\n") {
						if n := ansi.StringWidth(row); n > w {
							t.Errorf("row %d exceeds %d cells (%d): %q", i+1, w, n, row)
						}
						if strings.HasSuffix(row, " ") {
							t.Errorf("row %d has trailing space: %q", i+1, row)
						}
					}
					checkPartsGolden(t, name, out)
				})
			}
		}
	})

	t.Run("styled", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		for _, tc := range []struct {
			lang, mode string
			dark       bool
		}{
			{"ko", "dark", true},
			{"ko", "light", false},
			{"en", "dark", true},
			{"en", "light", false},
		} {
			name := fmt.Sprintf("brief-check-part-styled-%s-%s-80", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				t.Setenv("BIV_THEME", tc.mode)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				out := renderCard(f, tc.lang)
				if !strings.Contains(out, "\x1b[") {
					t.Fatal("styled brief-check card missing ANSI sequences")
				}
				for i, row := range strings.Split(out, "\n") {
					if n := ansi.StringWidth(row); n > 80 {
						t.Errorf("row %d exceeds 80 cells (%d): %q", i+1, n, ansi.Strip(row))
					}
				}
				checkPartsGolden(t, name, out)
			})
		}
	})
}
