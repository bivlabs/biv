package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func RegisterThreads(s *Server, v *View, ops *service.Threads) error {
	if v == nil || ops == nil || s.methods["blob/read"] == nil {
		return fmt.Errorf("register the ordered view before thread operations")
	}
	b := &threadBridge{view: v, ops: ops, exports: map[p.BlobRef]exportRef{}}
	if err := registerResume(s, ops); err != nil {
		return err
	}
	mem := service.MemoryControl{Threads: ops}
	handlers := map[string]Handler{
		p.TurnReceiptMethod:        method(service.ReceiptReader{Threads: ops}.Read),
		p.TurnDiagnosticsMethod:    method(service.TurnDiagnostics{Threads: ops}.Read),
		"memory/listNotes":         method(mem.List),
		"memory/listRemembered":    method(mem.Remembered),
		"memory/restoreNote":       method(mem.Restore),
		"memory/keepNote":          method(mem.Keep),
		"memory/saveNote":          method(mem.Save),
		"memory/correctNote":       method(mem.Correct),
		"memory/forgetNote":        method(mem.Forget),
		"memory/previewErase":      method(mem.Preview),
		p.MemoryEraseConfirmMethod: method(mem.Confirm),
		p.FolderStopMethod:         method(service.FolderStop{Checks: ops.Checks}.Stop),
		"thread/start":             method(ops.Start),
		"thread/fork":              method(ops.Fork),
		"thread/list":              method(ops.List),
		"thread/read":              method(b.read),
		"thread/export":            method(b.export),
		"thread/paths":             method(service.ThreadPaths{Threads: ops}.List),
		"thread/search":            method(service.ThreadSearch{Threads: ops}.Search),
		"thread/moved":             method(service.ThreadMoved{Threads: ops}.List),
		p.ThreadRouteMethod:        method(service.ThreadRoute{Threads: ops}.Choose),
		"turn/start":               method(ops.StartTurn),
		"turn/stop":                method(ops.Stop),
		"turn/steer":               method(ops.Steer),
		"approval/decide":          method(ops.Decide),
		"approval/pair":            method(ops.PairApprovals),
		"approval/decideProtected": method(ops.DecideProtected),
		"question/answer":          method(ops.Answer),
	}
	if ops.Language != nil {
		handlers["settings/language"] = method(ops.SetLanguage)
	}
	if ops.Reminders != nil {
		handlers[p.ThreadRemindersMethod] = method(service.ThreadReminders{Threads: ops, Now: v.now}.Read)
	}
	for k := range handlers {
		if s.methods[k] != nil {
			return fmt.Errorf("method already registered: %s", k)
		}
	}
	for k, h := range handlers {
		if err := s.Register(k, h); err != nil {
			return err
		}
	}
	ops.Reserve = b.reserve
	ops.SubscriptionZone = func() *time.Location {
		if s.methods["quota/read"] == nil {
			return nil
		}
		return v.now().Location()
	}
	s.language = ops.Language
	if ops.Language != nil {
		ops.Language.OnApplied(v.languages.enqueue)
	}
	s.pictures = ops.Pictures
	if ops.Pictures != nil {
		ops.Pictures.OnChanged(func(local bool) error { return picturesLocalPublish(v, ops.Language, local) })
	}
	s.methods["blob/read"] = b.blob(s.methods["blob/read"])
	return nil
}

func method[Q, R any](fn func(context.Context, control.Principal, Q) (R, error)) Handler {
	return func(ctx context.Context, who control.Principal, raw json.RawMessage) (json.RawMessage, *p.Error) {
		var q Q
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if len(raw) == 0 || raw[0] != '{' || d.Decode(&q) != nil {
			return nil, badParams("Invalid method parameters.")
		}
		r, err := fn(ctx, who, q)
		if err != nil {
			var signin *core.SignInRequiredError
			if errors.As(err, &signin) {
				message := "Sign in before starting a run."
				switch signin.Reason {
				case access.SignInLocked:
					message = "Unlock the saved credentials before starting a run."
				case access.SignInTransient:
					message = "Sign-in could not be checked. Try again later."
				case access.SignInUnverifiable:
					message = "Sign-in cannot be verified without a person on this route."
				}
				return nil, viewFault(p.ErrorKind("sign_in_required."+string(signin.Reason)), message)
			}
			if f := routeFault(err); f != nil {
				return nil, f
			}
			return nil, threadFault(err)
		}
		data, err := json.Marshal(r)
		if err != nil {
			return nil, threadFault(err)
		}
		return data, nil
	}
}

func routeFault(err error) *p.Error {
	var refused *service.RouteRefused
	if !errors.As(err, &refused) && !errors.As(service.RouteRefusal(err, present.English, time.Local), &refused) {
		return nil
	}
	kind := p.ErrorKind("limit.plan_window_used")
	if errors.Is(err, core.ErrSlotUnavailable) {
		kind = "sign_in_required." + p.ErrorKind(access.SignInAbsent)
	}
	f := viewFault(kind, refused.Text)
	f.Data.Display, f.Data.Route = &refused.Display, &refused.Report
	return f
}

func threadFault(err error) *p.Error {
	var decided *service.AlreadyDecided
	var limit *service.LimitError
	var refusal *service.SteerRefusal
	switch {
	case errors.As(err, &refusal):
		f := threadFault(refusal.Unwrap())
		f.Data.Delivery = refusal.Delivery
		return f
	case errors.Is(err, service.ErrAttendanceUnavailable):
		return viewFault(p.ErrRefused, err.Error())
	case errors.Is(err, service.ErrPreviewRefused):
		return &p.Error{Code: p.CodeInvalidParams, Message: "Preview refused", Data: &p.ErrorData{
			Kind: p.ErrRefused, Message: err.Error(), Display: &p.Display{Title: err.Error()}}}
	case errors.As(err, &decided):
		f := viewFault(p.ErrAlreadyDecided, decided.Error())
		f.Data.Approval, f.Data.Question = decided.Approval, decided.Question
		return f
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return viewFault(p.ErrCancelled, "The request was cancelled.")
	case errors.Is(err, core.ErrInvalid), errors.Is(err, images.ErrInvalid), errors.Is(err, memory.ErrInvalid):
		return badParams(err.Error())
	case errors.Is(err, core.ErrNotFound), errors.Is(err, images.ErrNotFound), errors.Is(err, memory.ErrNotFound):
		return viewFault(p.ErrNotFound, "The requested item was not found.")
	case errors.Is(err, core.ErrConflict), errors.Is(err, memory.ErrConflict):
		return viewFault(p.ErrConflict, "The request conflicts with the recorded state.")
	case errors.Is(err, access.ErrBindingMismatch):
		return viewFault(p.ErrConflict, "This conversation belongs to a different account.")
	case errors.Is(err, provider.ErrCredentials), errors.Is(err, provider.ErrAuthentication):
		return &p.Error{Code: p.CodeBiv, Message: "Sign-in required",
			Data: &p.ErrorData{Kind: p.ErrSignedOut, Message: "Sign in to start a new reply."}}
	case errors.As(err, &limit):
		return viewFault(p.ErrLimitReached, err.Error())
	case errors.Is(err, errUploadLimit):
		return viewFault(p.ErrLimitReached, err.Error())
	case errors.Is(err, control.ErrForbidden), errors.Is(err, control.ErrUnauthorized), errors.Is(err, control.ErrRevoked):
		return &p.Error{Code: p.CodeBiv, Message: "This operation is not permitted."}
	default:
		return &p.Error{Code: p.CodeInternal, Message: "The engine could not complete the request."}
	}
}
