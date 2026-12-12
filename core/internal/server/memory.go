package server

import (
	"net/http"
	"strconv"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
)

func (s *Server) updateMemory(w http.ResponseWriter, r *http.Request) {
	var change memory.Change
	if err := decodeBody(w, r, &change); err != nil {
		writeError(w, err)
		return
	}
	entry, err := s.Engine.UpdateMemory(r.Context(), change)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (s *Server) decideMemory(w http.ResponseWriter, r *http.Request) {
	var input core.MemoryDecisionRequest
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	p := authority(r).principal
	access := core.MemoryAccess{
		Owner: ownerClient(p),
		Key:   func(key memory.Key) bool { return memoryAllowed(p, key.Scope, key.Workspace, "write") },
		Source: func(source memory.Source) bool {
			if !workspaceAllowed(p, source.Workspace) {
				return false
			}
			if source.GoalID != "" && !p.AllowsGoal(source.GoalID) {
				return false
			}
			if source.RunID != "" {
				if goal, err := s.Engine.Goal(r.Context(), source.RunID); err == nil {
					return p.AllowsGoal(goal.ID)
				}
			}
			return s.authorizeRunReference(r, core.RunID(source.RunID)) == nil
		},
	}
	if err := s.authorizeRunReference(r, input.NotifyRunID); err != nil {
		writeError(w, err)
		return
	}
	decision, err := s.Engine.DecideMemory(r.Context(), input, access)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, decision)
}

func (s *Server) forgetMemory(w http.ResponseWriter, r *http.Request) {
	var input core.ForgetRequest
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	p := authority(r).principal
	if !p.IsOperator() && !ownerClient(p) || !memoryAllowed(p, input.Scope, input.Workspace, "write") {
		writeError(w, control.ErrForbidden)
		return
	}
	for _, run := range []core.RunID{input.NotifyRunID, sourceRun(input.Source)} {
		if err := s.authorizeRunReference(r, run); err != nil {
			writeError(w, err)
			return
		}
	}
	result, err := s.Engine.Forget(r.Context(), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func sourceRun(source *core.ForgetSource) core.RunID {
	if source == nil {
		return ""
	}
	return source.RunID
}

func (s *Server) eraseMemory(w http.ResponseWriter, r *http.Request) {
	var input core.EraseRequest
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	p := authority(r).principal
	allowed := ownerClient(p) || input.Token == "" && p.IsOperator()
	for _, key := range input.Records {
		allowed = allowed && memoryAllowed(p, key.Scope, key.Workspace, "write")
	}
	if !allowed {
		writeError(w, control.ErrForbidden)
		return
	}
	if input.Token == "" {
		scope, err := s.Engine.EraseScope(r.Context(), input)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, scope)
		return
	}
	receipt, err := s.Engine.Erase(r.Context(), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}

func (s *Server) gateRecall(w http.ResponseWriter, r *http.Request) {
	var input core.GateRequest
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	p := authority(r).principal
	if !memoryAllowed(p, input.MemoryScope, input.Workspace, "read") || input.GoalID != "" && !p.AllowsGoal(input.GoalID) {
		writeError(w, control.ErrForbidden)
		return
	}
	if err := s.authorizeRunReference(r, input.RunID); err != nil {
		writeError(w, err)
		return
	}
	result, err := s.Engine.GateRecall(r.Context(), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) searchConversations(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	if scope := values.Get("scope"); scope != "workspace" && scope != "all" {
		writeError(w, memory.ErrInvalid)
		return
	}
	query := core.ConversationQuery{Workspace: values.Get("workspace"), SessionID: core.SessionID(values.Get("session_id")),
		Query: values.Get("q")}
	if raw := values.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil {
			writeError(w, memory.ErrInvalid)
			return
		}
		query.Limit = limit
	}
	p := authority(r).principal
	agent, client := p.Valid() && !p.IsOperator() && !p.OwnerScope(), callerClient(r)
	result, err := core.SearchConversations(r.Context(), s.Engine, query, func(run core.Run) bool {
		return s.runAllowed(p, run) && (!agent || run.Request.ClientID == client)
	}, s.ConversationIndex)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func memoryKey(r *http.Request) memory.Key {
	return memory.Key{Scope: r.URL.Query().Get("scope"), Workspace: r.URL.Query().Get("workspace"), ID: r.PathValue("id")}
}

func (s *Server) getMemory(w http.ResponseWriter, r *http.Request) {
	entry, err := s.Engine.ReadMemory(r.Context(), memoryKey(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (s *Server) memoryHistory(w http.ResponseWriter, r *http.Request) {
	records, err := s.Engine.Memory.History(memoryKey(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, records)
}

func (s *Server) searchMemory(w http.ResponseWriter, r *http.Request) {
	query := memory.Query{Scope: r.URL.Query().Get("scope"), Workspace: r.URL.Query().Get("workspace"),
		Text: r.URL.Query().Get("q")}
	if raw := r.URL.Query().Get("related"); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			writeError(w, memory.ErrInvalid)
			return
		}
		query.Related = value
	}
	if raw := r.URL.Query().Get("include_retracted"); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			writeError(w, memory.ErrInvalid)
			return
		}
		query.IncludeRetracted = value
	}
	if raw := r.URL.Query().Get("include_inactive"); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			writeError(w, memory.ErrInvalid)
			return
		}
		query.IncludeInactive = value
	}
	result, err := s.Engine.SearchMemory(r.Context(), query)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) memorySource(w http.ResponseWriter, r *http.Request) {
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil || index < 0 {
		writeError(w, memory.ErrInvalid)
		return
	}
	var revision uint64
	if raw := r.URL.Query().Get("revision"); raw != "" {
		revision, err = strconv.ParseUint(raw, 10, 64)
		if err != nil {
			writeError(w, memory.ErrInvalid)
			return
		}
	}
	record, err := s.Engine.MemorySource(r.Context(), memoryKey(r), revision, index)
	if err != nil {
		writeError(w, err)
		return
	}
	if !workspaceAllowed(authority(r).principal, record.Source.Workspace) {
		writeError(w, control.ErrForbidden)
		return
	}
	if record.GoalEvent != nil {
		if !authority(r).principal.AllowsGoal(record.GoalEvent.GoalID) {
			writeError(w, control.ErrForbidden)
			return
		}
		writeJSON(w, http.StatusOK, record)
		return
	}
	if err := s.authorizeRunReference(r, core.RunID(record.Source.RunID)); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, record)
}
