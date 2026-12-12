package service

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestPrintReceiptUsesRecordedReplyRewrite(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var rewrites atomic.Int32
	b := &settlementBackend{reply: func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if strings.HasSuffix(in.RunID, ":words") {
			rewrites.Add(1)
			if in.Model != "fixture" || len(in.Tools) != 0 || in.WebSearch != nil || in.ImageGeneration || in.Credential.Mode != provider.OAuth {
				t.Errorf("rewrite not on original tool-free route: model=%s mode=%s", in.Model, in.Credential.Mode)
			}
			return provider.Turn{Text: `{"endpoint":"doorway"}`}, nil
		}
		return provider.Turn{Text: "An endpoint."}, nil
	}}
	e, r := settlementRun(t, ctx, b)
	awaitSettlementEvent(t, ctx, e, r.ID, func(ev core.Event) bool { return ev.Run != nil && ev.Run.State != core.Running })
	for range 2 {
		s, err := FinalReceipt(ctx, e, r.ID)
		if err != nil || s == nil || s.Receipt.Report == "" || !strings.Contains(s.Receipt.Report, "doorway") || strings.Contains(s.Receipt.Report, "endpoint") || rewrites.Load() != 1 {
			t.Fatalf("receipt=%+v attempts=%d err=%v", s, rewrites.Load(), err)
		}
	}
}
