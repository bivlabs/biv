package screen

import (
	"time"

	p "github.com/bivlabs/biv/core/protocol"
)

const signInWarningWindow = 24 * time.Hour

func expiredSignIn(v p.AuthState, now time.Time) bool {
	return v.State == p.Expired || v.State == p.SignedIn && v.ExpiresAt != nil && !v.ExpiresAt.After(now)
}

func (m *Model) signInWarning() (string, time.Duration) {
	now := m.now()
	var next time.Duration
	var nearest time.Time
	var warning string
	for _, v := range m.providers() {
		name := "ChatGPT"
		switch v.Provider {
		case "openai":
		case "anthropic":
			name = "Claude"
		default:
			continue
		}
		until := time.Duration(0)
		if v.ExpiresAt != nil {
			until = v.ExpiresAt.Sub(now)
		}
		switch {
		case expiredSignIn(v, now):
			return name + m.words(": sign-in expired · Sign in again", " 연결 만료 · 다시 로그인해 주세요"), 0
		case v.State != p.SignedIn || v.ExpiresAt == nil:
			continue
		case until > signInWarningWindow:
			until -= signInWarningWindow
		case nearest.IsZero() || v.ExpiresAt.Before(nearest):
			nearest = *v.ExpiresAt
			at := nearest.In(now.Location()).Format("15:04")
			warning = name + m.words(" sign-in expires at "+at, " 연결이 "+at+"에 만료돼요")
		}
		if next == 0 || until < next {
			next = until
		}
	}
	return warning, next
}
