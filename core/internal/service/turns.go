package service

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"

	credentials "github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

func (s *Threads) StartTurn(ctx context.Context, who control.Principal, q p.TurnStartParams) (p.TurnResult, error) {
	var out p.TurnResult
	if q.InputSource != "" && q.InputSource != p.InputTyped && q.InputSource != p.InputPasted {
		return out, core.ErrInvalid
	}
	off, err := skillsOff(q.Options)
	if err != nil {
		return out, err
	}
	named, err := runNamesFrom(q.Options)
	if err != nil {
		return out, err
	}
	mask, groupsOff, err := toolMaskFrom(q.Options)
	if err != nil {
		return out, err
	}
	once, err := onceFrom(q.Options)
	if err != nil {
		return out, err
	}
	if err := checkAttendance(ctx, who, q.Attendance); err != nil {
		return out, err
	}
	adoptAttended(ctx, s, who, q.Thread, q.Attendance)
	if err := checkThreadBinding(ctx, who, q.Thread, q.Attendance); err != nil {
		return out, err
	}
	if err := require(who, "submit"); err != nil {
		return out, err
	}
	reserved, first := s.reserved(q.Thread)
	mode, err := turnModeFrom(q.Options, first)
	if err != nil {
		return out, err
	}
	runs, err := s.history(ctx, who, q.Thread)
	if err != nil {
		return out, err
	}
	m, unlock, err := s.mutation(who, "turn/start", q.RequestKey, q)
	if err != nil {
		return out, err
	}
	defer unlock()
	if event, ok, err := s.receipt(m); err != nil {
		return out, err
	} else if ok {
		if event.Run == nil || !s.Checks.Run(who, *event.Run) {
			return out, control.ErrForbidden
		}
		if err := s.Input(ctx, who, "", true, &event.Run.Request); err != nil {
			return out, err
		}
		out, err = s.turn(ctx, event.RunID, event.Sequence)
		out.MemoryErase = memoryRequest(who, q.Text, event.Run.Request, runtools.EraseInstruction, "write")
		out.MemoryList = memoryRequest(who, q.Text, event.Run.Request, runtools.ListInstruction, "read")
		return out, err
	}
	req := core.Request{RequestID: m.Key, Prompt: q.Text, Mode: "work", AllowWrite: access.Grant(who, "write"), AllowExec: access.Grant(who, "exec"), ApprovalPolicy: "guarded", ToolMask: mask, ToolsOff: groupsOff, Once: once}
	if first {
		req.Workspace, req.Fork = reserved.workspace, reserved.fork
		origin := reserved.origin
		origin.Name, origin.Origin = named.Name, named.Origin
		m.Reservation = &origin
		if req.Fork != nil {
			src, _, err := s.Engine.Status(req.Fork.RunID)
			if err != nil {
				return out, err
			}
			if src.Depth != 0 || src.ParentRunID != "" || p.ThreadID(src.SessionID) != reserved.parent || src.Sequence < req.Fork.Sequence || src.State == core.Running {
				return out, core.ErrConflict
			}
			if err := require(who, "read"); err != nil {
				return out, err
			}
		}
	} else {
		if named != (runNames{}) {
			return out, core.ErrInvalid
		}
		if len(runs) == 0 {
			return out, core.ErrNotFound
		}
		req.SessionID = core.SessionID(q.Thread)
		req.Workspace = runs[len(runs)-1].Request.Workspace
	}
	req.ExecutionPath = turnPathFrom(q.Options, req)
	declared := core.ThreadAttendance(core.SessionID(q.Thread)) != ""
	if !declared {
		if err := selectTurnRoute(ctx, s, &req, q.Thread, runs, q.Loop); err != nil {
			return out, err
		}
	}
	if len(q.Attachments) > images.MaxImages {
		return out, core.ErrInvalid
	}
	if err := turnPolicy(s, who, &req, first && req.Fork == nil, q.Loop); err != nil {
		return out, err
	}
	if err := applyTurnMode(s.Engine, &req, runs, mode); err != nil {
		return out, err
	}
	req.PrivateValues = req.Loop.Version == 1 && PrivateValuesOn(ctx)
	req.Unattended = req.Loop.Version == 1 && declared
	var pairing *control.Pairing
	var erase, list string
	if declared {
		c := connectionFor(ctx, who)
		c.mu.RLock()
		pairing = c.pairing
		c.mu.RUnlock()
		if core.ThreadAttendance(core.SessionID(q.Thread)) == p.Attended && pairing.Live(c.client, req.Workspace) {
			req.Unattended = false
			if req.Loop.Version == 1 && q.InputSource == p.InputTyped {
				req.OwnerInput = &core.OwnerInput{}
				erase = memoryRequest(who, req.Prompt, req, runtools.EraseInstruction, "write")
				list = memoryRequest(who, req.Prompt, req, runtools.ListInstruction, "read")
				op, value := runtools.PreferenceInstruction(req.Prompt)
				req.AllowMemoryWrite = erase == "" && !runtools.ListInstruction(req.Prompt) && op != "" && value != "" && access.Memory(who, req.MemoryScope, req.Workspace, "write")
			}
		}
	}
	if declared {
		if err := selectTurnRoute(ctx, s, &req, q.Thread, runs, q.Loop); err != nil {
			return out, err
		}
		if req.Unattended {
			if err := core.PinUnattendedSubscription(ctx, s.Engine, &req); err != nil {
				return out, routeRefusal(ctx, s, err)
			}
		}
	}
	if s.Policy != nil && req.Loop.Version == 1 {
		applyLoopOffers(ctx, s.Engine, &req, off)
	}
	for _, b := range q.Attachments {
		id, ok := strings.CutPrefix(string(b), "blob:")
		if !ok || !images.ValidID(id) {
			return out, core.ErrInvalid
		}
		if err := s.Images(ctx, who, req.Workspace, []images.Ref{{ID: id}}); err != nil {
			return out, err
		}
		ref, _, err := s.Engine.Images.Get(ctx, id)
		if err != nil {
			return out, err
		}
		req.Images = append(req.Images, ref)
	}
	if err := s.Input(ctx, who, "", true, &req); err != nil {
		return out, err
	}
	if err := access.StampRequest(who, &req); err != nil {
		return out, err
	}
	req, err = core.ParseRequest(req)
	if err != nil {
		return out, err
	}
	release, err := AdmitClient(s.Engine, who, req, func() bool { return false })
	if err != nil {
		return out, err
	}
	defer release()
	work := s.WorkAccess(who)
	if core.ThreadAttendance(core.SessionID(q.Thread)) != "" {
		c := ctx.Value(attendanceKey{}).(*attendanceConnection)
		ctx = core.WithPairing(ctx, pairing)
		work.Commit = func(ctx context.Context, write func() error) error {
			if req.OwnerInput != nil {
				return pairing.TaskCommit(ctx, c.client, req.Workspace, func() error { return c.whileBound(q.Thread, write) })
			}
			return who.Commit(ctx, func() error { return c.whileBound(q.Thread, write) })
		}
	}
	_, err = s.Engine.SubmitWithWorkAccess(core.WithMutation(ctx, m, work.Commit), req, work)
	if err != nil {
		if errors.Is(err, credentials.ErrBindingMismatch) && s.Availability != nil &&
			!(req.Provider == provider.Anthropic && req.Auth == provider.OAuth) &&
			s.Availability(req.Provider, req.Auth) == credentials.NotSignedIn {
			return out, provider.ErrCredentials
		}
		return out, routeRefusal(ctx, s, err)
	}
	e, found, err := s.receipt(m)
	if err != nil {
		return out, err
	}
	if !found {
		return out, core.ErrConflict
	}
	if first {
		s.mu.Lock()
		delete(s.keys, reserved.origin.Key)
		delete(s.empty, q.Thread)
		s.mu.Unlock()
	}
	out, err = s.turn(ctx, e.RunID, e.Sequence)
	out.MemoryErase, out.MemoryList = erase, list
	return out, err
}

func turnPolicy(s *Threads, who control.Principal, req *core.Request, firstVisit bool, loop p.LoopRequest) error {
	if s.Policy != nil {
		reads := 8
		if loop != (p.LoopRequest{}) {
			if loop.Validate() != nil {
				return core.ErrInvalid
			}
			reads = loop.Reads
		}
		o := s.Policy(turnpolicy.Grants{Write: req.AllowWrite, Exec: req.AllowExec,
			ReadUserMemory: access.Memory(who, "user", "", "read"), ReadWorkspaceMemory: access.Memory(who, "workspace", req.Workspace, "read")}, firstVisit, reads)
		req.Instructions, req.ObserveWorkspace, req.MemoryScope = o.Instructions, o.ObserveWorkspace, o.MemoryScope
		req.Research, req.Browser = o.Research, o.Browser
		req.WorkDisposition.Version = o.WorkDispositionVersion
		req.Loop = p.LoopRequest{Version: o.LoopVersion, Reads: o.Reads}
	} else {
		req.Loop = loop
	}
	if req.Loop.Version == 1 {
		req.MaxRetries = turnpolicy.MaxRetries
	}
	return nil
}

func memoryRequest(who control.Principal, text string, r core.Request, recognized func(string) bool, action string) string {
	if r.OwnerInput == nil || r.Loop.Version != 1 || r.MemoryScope == "" || !recognized(text) ||
		!access.Memory(who, r.MemoryScope, r.Workspace, action) {
		return ""
	}
	return r.MemoryScope
}

func applyLoopOffers(ctx context.Context, e *core.Engine, req *core.Request, off []string) {
	code := selectLoopCode(ctx, e, *req)
	req.CodeMap, req.LSPServers = code.CodeMap, code.LSPServers
	req.Instructions += code.instructions()
	if req.AutoSkills == nil {
		req.AutoSkills = packCandidates(ctx, e.Skills, req.Workspace, off)
	}
}

func (s *Threads) authorizeTurn(ctx context.Context, who control.Principal, id p.TurnID, execution bool) error {
	if err := require(who, "control"); err != nil {
		return err
	}
	r, _, err := s.Engine.Status(core.RunID(id))
	if err != nil {
		return err
	}
	if !s.Checks.Run(who, r) {
		return control.ErrForbidden
	}
	if execution {
		return s.Execution(ctx, who, r.Request)
	}
	return nil
}

func (s *Threads) Stop(ctx context.Context, who control.Principal, q p.TurnStopParams) (p.TurnResult, error) {
	var out p.TurnResult
	if err := s.authorizeTurn(ctx, who, q.Turn, false); err != nil {
		return out, err
	}
	root, _, err := s.Engine.Status(core.RunID(q.Turn))
	if err != nil {
		return out, err
	}
	treeStop := root.Request.Loop.Version == 1 && root.Attendance == p.Unattended && root.Depth == 0
	if treeStop && !access.OwnsTask(who, root.Request.ClientID) {
		return out, control.ErrForbidden
	}
	m, release, err := s.mutation(who, "turn/stop", q.RequestKey, q)
	if err != nil {
		return out, err
	}
	defer release()
	e, ok, err := s.receipt(m)
	if err != nil {
		return out, err
	}
	if !ok {
		e, err = core.StopOnce(core.WithMutation(ctx, m, who.Commit), s.Engine, core.RunID(q.Turn))
		if err != nil {
			return out, err
		}
	}
	cut := e.Sequence
	if treeStop {
		cut, err = s.finishTreeStop(ctx, who, root, q.RequestKey, e)
		if err != nil {
			return out, err
		}
	}
	ack, err := s.turn(ctx, e.RunID, cut)
	ack.Turn.Items = nil
	return ack, err
}

type SteerRefusal struct {
	Delivery p.SteerDelivery
	err      error
}

func (r *SteerRefusal) Error() string { return r.err.Error() }
func (r *SteerRefusal) Unwrap() error { return r.err }

func (s *Threads) Steer(ctx context.Context, who control.Principal, q p.TurnSteerParams) (p.Empty, error) {
	var out p.Empty
	if q.InputSource != "" && q.InputSource != p.InputTyped && q.InputSource != p.InputPasted {
		return out, core.ErrInvalid
	}
	if err := s.authorizeTurn(ctx, who, q.Turn, true); err != nil {
		return out, err
	}
	m, release, err := s.mutation(who, "turn/steer", q.RequestKey, q)
	if err != nil {
		return out, err
	}
	defer release()
	if _, ok, err := s.receipt(m); ok || err != nil {
		return out, err
	}
	i := core.Instruction{RequestID: rand.Text(), Text: q.Text}
	commit := who.Commit
	if c := connectionFor(ctx, who); q.InputSource == p.InputTyped && c != nil {
		r, _, err := s.Engine.Status(core.RunID(q.Turn))
		if err != nil {
			return out, err
		}
		c.mu.RLock()
		pair := c.pairing
		bound := c.threads[p.ThreadID(r.SessionID)]
		c.mu.RUnlock()
		if bound && r.ParentRunID == "" && r.Attendance == p.Attended && r.Request.Loop.Version == 1 &&
			c.client == r.Request.ClientID && pair.Live(c.client, r.Request.Workspace) {
			i.OwnerInput = &core.OwnerInput{}
			ctx = core.WithPairing(ctx, pair)
			commit = func(ctx context.Context, write func() error) error {
				return pair.TaskCommit(ctx, c.client, r.Request.Workspace, func() error {
					return c.whileBound(p.ThreadID(r.SessionID), write)
				})
			}
		}
	}
	if err := s.Input(ctx, who, string(q.Turn), false, &i); err != nil {
		return out, err
	}
	_, err = s.Engine.Steer(core.WithMutation(ctx, m, commit), core.RunID(q.Turn), i)
	switch {
	case errors.Is(err, core.ErrPausedForAnswer):
		return out, &SteerRefusal{p.SteerNotNow, err}
	case errors.Is(err, core.ErrNotAccepting):
		return out, &SteerRefusal{p.SteerNotTaken, err}
	}
	return out, err
}
