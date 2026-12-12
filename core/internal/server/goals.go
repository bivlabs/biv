package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"

	"github.com/bivlabs/biv/core/internal/core"
)

func (s *Server) createGoal(w http.ResponseWriter, r *http.Request) {
	var input core.GoalSpec
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	if err := stampRequest(r, &input.Template); err != nil {
		writeError(w, err)
		return
	}
	release, err := s.admitClient(r, input.Template, func() bool {
		goals, err := s.Engine.Goals(r.Context(), "")
		return err == nil && slices.ContainsFunc(goals, func(goal core.Goal) bool {
			return goal.Spec.RequestID == input.RequestID
		})
	})
	if err != nil {
		writeError(w, err)
		return
	}
	event, err := s.Engine.CreateGoal(r.Context(), input)
	release()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, event)
}

func (s *Server) listGoals(w http.ResponseWriter, r *http.Request) {
	goals, err := s.Engine.Goals(r.Context(), r.URL.Query().Get("workspace"))
	if err != nil {
		writeError(w, err)
		return
	}
	p := authority(r).principal
	visible := make([]core.Goal, 0, len(goals))
	for _, goal := range goals {
		if workspaceAllowed(p, goal.Spec.Template.Workspace) && p.AllowsGoal(goal.ID) {
			visible = append(visible, goal)
		}
	}
	writeJSON(w, http.StatusOK, visible)
}

func (s *Server) goalStatus(w http.ResponseWriter, r *http.Request) {
	goal, err := s.Engine.Goal(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, goal)
}

func (s *Server) goalActivity(w http.ResponseWriter, r *http.Request) {
	activity, err := s.Engine.GoalActivity(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, activity)
}

func (s *Server) changeGoal(w http.ResponseWriter, r *http.Request) {
	var input core.GoalChange
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	event, err := s.Engine.ChangeGoalWithAccess(r.Context(), r.PathValue("id"), input, s.goalRecoveryAccess(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, event)
}

func (s *Server) goalEvents(w http.ResponseWriter, r *http.Request) {
	var cursor uint64
	if raw := r.URL.Query().Get("after"); raw != "" {
		value, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			writeError(w, core.ErrInvalid)
			return
		}
		cursor = value
	}
	id := r.PathValue("id")
	events, changed, err := s.Engine.GoalEvents(r.Context(), id, cursor)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	controller, encoder := http.NewResponseController(w), json.NewEncoder(w)
	for {
		for _, event := range events {
			if err := encoder.Encode(event); err != nil {
				return
			}
			cursor = event.Sequence
		}
		if err := controller.Flush(); err != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		}
		events, changed, err = s.Engine.GoalEvents(r.Context(), id, cursor)
		if err != nil {
			return
		}
	}
}
