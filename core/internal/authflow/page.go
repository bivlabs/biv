package authflow

import (
	_ "embed"
	"html"
	"io"
	"net/http"
	"strconv"
	"strings"
)

//go:embed signin.html
var signinPage string

const (
	pageAccepted  = "accepted"
	pageCancelled = "cancelled"
	pageFailed    = "failed"
	pageInvalid   = "invalid"
	pageUnsaved   = "unsaved"
)

type pageCopy struct{ heading, next string }

var englishPages = map[string]pageCopy{
	pageAccepted:  {"Finishing sign-in", "You can close this window and check the result in Biv."},
	pageCancelled: {"Sign-in cancelled", "You can close this window. To sign in again, return to Biv."},
	pageFailed:    {"Couldn't finish signing in", "Close this window, return to Biv and try again."},
	pageInvalid:   {"This sign-in link no longer works", "Close this window and start a new sign-in from Biv."},
	pageUnsaved:   {"Sign-in could not be saved", "Close this window and try signing in again from Biv in a moment."},
}

var koreanPages = map[string]pageCopy{
	pageAccepted:  {"로그인을 마무리하고 있어요", "이 창을 닫고 Biv에서 결과를 확인해 주세요."},
	pageCancelled: {"로그인이 취소됐어요", "이 창을 닫아도 돼요. 다시 로그인하려면 Biv로 돌아가 주세요."},
	pageFailed:    {"로그인을 마치지 못했어요", "이 창을 닫고 Biv로 돌아가 다시 시도해 주세요."},
	pageInvalid:   {"이 로그인 링크는 더 이상 쓸 수 없어요", "이 창을 닫고 Biv에서 로그인을 다시 시작해 주세요."},
	pageUnsaved:   {"로그인 정보를 저장하지 못했어요", "이 창을 닫고 잠시 후 Biv에서 다시 로그인해 주세요."},
}

func writePage(w http.ResponseWriter, status int, state, language string) {
	lang, words := "en", englishPages[state]
	if language == "ko" {
		lang, words = "ko", koreanPages[state]
	}
	page := strings.NewReplacer(
		`<html lang="en">`, `<html lang="`+lang+`">`,
		"{{state}}", html.EscapeString(state),
		"{{heading}}", html.EscapeString(words.heading),
		"{{next}}", html.EscapeString(words.next),
	).Replace(signinPage)
	header := w.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Content-Length", strconv.Itoa(len(page)))
	header.Set("Cache-Control", "no-store")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, page)
}
