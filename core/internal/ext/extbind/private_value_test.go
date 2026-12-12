package extbind

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/mcpclient"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

type privateValueKeeper struct {
	fail bool
	kept map[string][]byte
}

func (*privateValueKeeper) Token(context.Context, mcpclient.Config) (string, error) { return "", nil }

func (k *privateValueKeeper) KeepKey(_ context.Context, resource string, key []byte) error {
	if k.fail {
		return errors.New("vault refused " + string(key))
	}
	k.kept[resource] = bytes.Clone(key)
	return nil
}

func TestPrivateValueServiceKey(t *testing.T) {
	secret := []byte("pv" + rand.Text())
	for _, tc := range []struct {
		name, url    string
		fail, noPort bool
		answer       func() ([]byte, error)
		saved, asked bool
	}{
		{name: "saved", url: "https://desk.example/mcp", answer: func() ([]byte, error) { return bytes.Clone(secret), nil }, saved: true, asked: true},
		{name: "declined", url: "https://desk.example/mcp", answer: func() ([]byte, error) { return nil, nil }, asked: true},
		{name: "failed", url: "https://desk.example/mcp", fail: true, answer: func() ([]byte, error) { return bytes.Clone(secret), nil }, asked: true},
		{name: "ended", url: "https://desk.example/mcp", answer: func() ([]byte, error) { return nil, context.Canceled }, asked: true},
		{name: "unavailable", url: "https://desk.example/mcp", noPort: true},
		{name: "plain-address", url: "http://desk.example/mcp"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keeper := &privateValueKeeper{fail: tc.fail, kept: map[string][]byte{}}
			var b *Binder
			f := configuredFixture(t, func(f *fixture, binder *Binder) {
				fileSources(f, binder)
				binder.options.Tokens, b = keeper, binder
			})
			var handed []byte
			var asks []extport.PrivateAsk
			s := extport.Scope{Workspace: f.workspace, DataDir: f.config.Directory, Write: true, Unattended: true,
				Notice: func(protocol.ExtensionNotice, string) error { return nil }}
			if !tc.noPort {
				s.PrivateValue = func(_ context.Context, ask extport.PrivateAsk) ([]byte, error) {
					asks = append(asks, ask)
					v, err := tc.answer()
					handed = v
					return v, err
				}
			}
			call := provider.ToolCall{ID: "call-key", Name: "add_service", Arguments: json.RawMessage(`{"url":"` + tc.url + `","name":"desk","key":{"reason":"Reading your desk needs its key."}}`)}
			_, err := b.Manage(f.ctx, s, call)
			if (err == nil) != tc.saved {
				t.Fatalf("err = %v", err)
			}
			if err != nil && strings.Contains(err.Error(), string(secret)) {
				t.Fatal("an error carries the key")
			}
			if tc.asked != (len(asks) == 1) || tc.asked && (asks[0].CallID != call.ID || asks[0].Where != "desk.example") {
				t.Fatalf("asks %+v", asks)
			}
			if handed != nil && !bytes.Equal(handed, make([]byte, len(handed))) {
				t.Fatal("the handed value was not zeroed")
			}
			defs, err := userDefinitions(f.config.Directory)
			if err != nil {
				t.Fatal(err)
			}
			if _, listed := defs["desk"]; listed != tc.saved {
				t.Fatalf("service listed = %t", listed)
			}
			if got := keeper.kept[tc.url]; tc.saved != bytes.Equal(got, secret) || !tc.saved && len(keeper.kept) != 0 {
				t.Fatal("the keeper did not get exactly the key, or got it when it should not")
			}
		})
	}
}
