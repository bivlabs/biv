package conn

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
)

func invoke[P, R any](t *testing.T, ctx context.Context, m p.Message, ch chan outcome, f func(context.Context, P) (R, error)) {
	params := unmarshal[P](t, m.Params)
	go func() { v, err := f(ctx, params); ch <- outcome{v, err} }()
}

func (s *player) startCall(t *testing.T, m p.Message) {
	c := s.client
	ch := make(chan outcome, 1)
	s.results[m.ID] = ch
	switch m.Method {
	case "process/cleanup":
		invoke(t, s.ctx, m, ch, c.CleanupProcesses)
	case "quota/read":
		go func() { v, err := c.QuotaRead(s.ctx); ch <- outcome{v, err} }()
	case "computer/status":
		go func() { v, err := c.ComputerStatus(s.ctx); ch <- outcome{v, err} }()
	case "computer/pause":
		invoke(t, s.ctx, m, ch, c.PauseComputer)
	case "thread/start":
		invoke(t, s.ctx, m, ch, c.StartThread)
	case "thread/list":
		invoke(t, s.ctx, m, ch, c.ListThreads)
	case "thread/read":
		invoke(t, s.ctx, m, ch, c.ReadThread)
	case p.TurnResumeMethod:
		invoke(t, s.ctx, m, ch, c.ResumeTurn)
	case p.TurnReceiptMethod:
		invoke(t, s.ctx, m, ch, c.TurnReceipt)
	case "turn/stop":
		invoke(t, s.ctx, m, ch, c.StopTurn)
	case "turn/start":
		if unmarshal[p.TurnStartParams](t, m.Params).Loop.Version != 0 {
			invoke(t, s.ctx, m, ch, func(ctx context.Context, v p.TurnStartParams) (p.TurnResult, error) {
				return call[p.TurnResult](ctx, c, "turn/start", v)
			})
		} else {
			invoke(t, s.ctx, m, ch, c.StartTurn)
		}
	case "approval/decide":
		invoke(t, s.ctx, m, ch, c.DecideApproval)
	case "question/answer":
		invoke(t, s.ctx, m, ch, c.AnswerQuestion)
	case "blob/upload":
		invoke(t, s.ctx, m, ch, c.UploadBlobChunk)
	case "auth/status":
		go func() { v, err := c.AccountStatus(s.ctx); ch <- outcome{v, err} }()
	case "auth/login":
		invoke(t, s.ctx, m, ch, (&Accounts{c}).Login)
	case "auth/cancel":
		invoke(t, s.ctx, m, ch, func(ctx context.Context, v p.AuthCancelParams) (p.Empty, error) {
			return p.Empty{}, (&Accounts{c}).Cancel(ctx, v)
		})
	case "auth/logout":
		invoke(t, s.ctx, m, ch, (&Accounts{c}).Logout)
	case "settings/language":
		invoke(t, s.ctx, m, ch, func(ctx context.Context, v p.SettingsLanguageParams) (p.Empty, error) {
			return p.Empty{}, c.SetLanguage(ctx, v)
		})
	case "preview/open":
		invoke(t, s.ctx, m, ch, func(ctx context.Context, v p.PreviewOpenParams) (p.Empty, error) {
			return p.Empty{}, c.OpenPreview(ctx, v.Item)
		})
	case "thread/export":
		ctx, cancel := context.WithCancel(s.ctx)
		s.stopExport = cancel
		invoke(t, ctx, m, ch, func(ctx context.Context, v p.ThreadExportParams) (p.ThreadExportResult, error) {
			return call[p.ThreadExportResult](ctx, c, "thread/export", v)
		})
	default:
		t.Fatalf("unsupported recorded request %s", m.Method)
	}
}

func checkChange(t *testing.T, s *view.State, m p.Message) {
	t.Helper()
	switch m.Method {
	case "quota/updated":
		if !reflect.DeepEqual(s.Quota, unmarshal[p.QuotaChanged](t, m.Params).Windows) {
			t.Fatal("quota update did not replace the window list")
		}
	case "computer/updated":
		want := unmarshal[p.ComputerChanged](t, m.Params).Computer
		if !reflect.DeepEqual(s.Computer, &want) {
			t.Fatalf("computer update: got %+v, want %+v", s.Computer, want)
		}
	case "turn/started":
		v := unmarshal[p.TurnChanged](t, m.Params).Turn
		if s.ActiveTurns[v.ID].State != v.State {
			t.Fatal("turn not active")
		}
	case "auth/updated":
		a := unmarshal[p.AuthChanged](t, m.Params).Auth
		if !slices.ContainsFunc(s.Auth, func(v p.AuthState) bool { return reflect.DeepEqual(a, v) }) {
			t.Fatal("account update was not reduced")
		}
	case "item/started", "item/updated", "item/completed":
		v := unmarshal[p.ItemChanged](t, m.Params).Item
		if !reflect.DeepEqual(s.Items[v.ID], v) {
			t.Fatalf("%s did not replace %s", m.Method, v.ID)
		}
	case "item/delta":
		d := unmarshal[p.ItemDelta](t, m.Params)
		if d.Item == "item-list" && s.Items[d.Item].Detail.Output != d.Output {
			t.Fatalf("lost tool output: %+v", s.Items[d.Item])
		}
		if d.Seq == 313 && s.Items[d.Item].Text != "Plant mint in a separate pot." {
			t.Fatalf("before completion: %q", s.Items[d.Item].Text)
		}
	case "approval/requested", "approval/resolved":
		a := unmarshal[p.ApprovalChanged](t, m.Params).Approval
		v, ok := s.Approvals[a.ID]
		if ok != (m.Method == "approval/requested") || ok && !reflect.DeepEqual(v, a) {
			t.Fatalf("incorrect pending approval %s", a.ID)
		}
	case "question/requested", "question/answered":
		q := unmarshal[p.QuestionChanged](t, m.Params).Question
		v, ok := s.Questions[q.ID]
		if ok != (m.Method == "question/requested") || ok && !reflect.DeepEqual(v, q) {
			t.Fatalf("incorrect pending question %s", q.ID)
		}
	}
}

func checkFinal(t *testing.T, name, who string, s view.State) {
	t.Helper()
	type final struct {
		seq   uint64
		items int
		last  p.ItemID
	}
	want, known := map[string]final{
		"start-to-end": {53, 3, "item-reply"}, "slow-client": {316, 2, "item-summary"},
		"approval": {228, 4, "item-reply"}, "question": {77, 4, "item-reply"},
		"error": {73, 0, ""}, "resume": {938, 0, ""},
		"loop-checks-en": {35, 16, "turn-checks:47"}, "loop-checks-ko": {35, 16, "turn-checks:47"},
		"loop-computer-en": {33, 11, "turn-computer:17"}, "loop-computer-ko": {33, 11, "turn-computer:17"},
		"loop-en": {14, 4, "turn-undo:11"}, "loop-ko": {14, 4, "turn-undo:11"},
		"loop-plan-usage-en": {7, 2, "turn-guide:5"}, "loop-plan-usage-ko": {7, 2, "turn-guide:5"},
		"loop-ext-en": {23, 9, "turn-extensions:12"}, "loop-ext-ko": {23, 9, "turn-extensions:12"},
		"interactive-turn":                {11, 3, "JHLYOTIFVZXD3KYK4ZNEXHH6U4:10"},
		"upload":                          {9, 2, "ZH72U7NHKAOOIDXCYNNZD6VXG7:8"},
		"accounts":                        {8, 0, ""},
		"limits":                          {14, 4, "limits-turn:10"},
		"computer-state":                  {39, 12, "computer-second:9"},
		"language":                        {12, 3, "answer:10"},
		"preview":                         {0, 8, "preview-turn:32"},
		"preview-card":                    {0, 0, ""},
		"process-cleanup":                 {10, 0, ""},
		"gate-attendance":                 {1, 0, ""},
		"gate-resume-tree-stop":           {0, 0, ""},
		"gate-receipt-attended-pending":   {0, 0, ""},
		"gate-receipt-attended-failed":    {0, 0, ""},
		"gate-receipt-unattended-pending": {0, 0, ""},
		"gate-receipt-unattended-failed":  {0, 0, ""},
	}[name]
	if !known {
		t.Fatalf("missing final expectations for %s", name)
	}
	if name == "resume" && who == "b" {
		want = final{815, 2, "item-proof"}
	}
	threads, active := 1, 0
	if name == "gate-resume-tree-stop" || strings.HasPrefix(name, "gate-receipt-") {
		threads = 0
	}
	if name == "preview" {
		active = 1
		if turn, ok := s.ActiveTurns["preview-turn"]; !ok || turn.State != p.TurnRunning {
			t.Fatalf("preview turn should still be running: %+v", s.ActiveTurns)
		}
	}
	if name == "accounts" {
		threads = 0
		if len(s.Auth) != 2 || s.Auth[0].Provider != "openai" || s.Auth[0].State != p.SignedOut ||
			s.Auth[1].Provider != "anthropic" || s.Auth[1].State != p.SignedOut || !s.Auth[1].Installed {
			t.Fatalf("unexpected final accounts: %+v", s.Auth)
		}
	}
	if s.Incarnation == "" || s.Seq != want.seq || len(s.Items) != want.items || len(s.Order) != want.items || len(s.Threads) != threads ||
		len(s.ActiveTurns) != active || len(s.Approvals)+len(s.Questions) != 0 || want.last != "" && s.Order[len(s.Order)-1] != want.last {
		t.Fatalf("%s/%s final cursor %d, items %v, active %v, gates %v/%v", name, who, s.Seq, s.Order, s.ActiveTurns, s.Approvals, s.Questions)
	}
	if name == "start-to-end" && !slices.Equal(s.Order, []p.ItemID{"item-prompt", "item-list", "item-reply"}) {
		t.Fatalf("order: %v", s.Order)
	}
}
