package conn

import (
	"testing"
	"testing/synctest"

	p "github.com/bivlabs/biv/core/protocol"
)

func TestSetLanguageWire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, c, e := pipe(t)
		q := p.SettingsLanguageParams{Language: "ko", RequestKey: "change"}
		done := make(chan error, 1)
		go func() { done <- c.SetLanguage(ctx, q) }()
		m := e.read(t)
		if m.Method != "settings/language" || unmarshal[p.SettingsLanguageParams](t, m.Params) != q {
			t.Fatal(m)
		}
		e.send(t, p.Message{ID: m.ID, Result: raw(t, p.Empty{})})
		if err := take(t, ctx, done); err != nil {
			t.Fatal(err)
		}
	})
}
