package view

import (
	"encoding/json"
	"errors"
	"slices"

	p "github.com/bivlabs/biv/core/protocol"
)

type GateResolution struct {
	Seq      uint64
	Approval *p.Approval
	Question *p.Question
}

func (s *State) Apply(m p.Message) error {
	if m.Kind() != p.KindNotification {
		return errors.New("expected notification")
	}
	var change p.Change
	if err := json.Unmarshal(m.Params, &change); err != nil {
		return err
	}
	if change.Seq == 0 {
		return errors.New("missing sequence")
	}
	if change.Seq <= s.Seq {
		return nil
	}
	if s.Items == nil {
		*s = empty()
	}
	if err := s.reduce(m); err != nil {
		return err
	}
	s.Seq = change.Seq
	return nil
}

func (s *State) reduce(m p.Message) error {
	switch m.Method {
	case "thread/updated":
		var n p.ThreadUpdated
		if err := json.Unmarshal(m.Params, &n); err != nil {
			return err
		}
		s.Threads[n.Thread.ID] = n.Thread
	case "thread/removed":
		var n p.ThreadRemoved
		if err := json.Unmarshal(m.Params, &n); err != nil {
			return err
		}
		if n.State != p.ThreadRemovedRestored {
			delete(s.Threads, n.Thread)
		}
		s.Removed = append(s.Removed[max(0, len(s.Removed)-31):], n)
	case "turn/started", "turn/completed":
		var n p.TurnChanged
		if err := json.Unmarshal(m.Params, &n); err != nil {
			return err
		}
		s.turn(n.Turn, m.Method == "turn/started")
	case "item/started", "item/updated", "item/completed":
		var n p.ItemChanged
		if err := json.Unmarshal(m.Params, &n); err != nil {
			return err
		}
		s.put(n.Item)
	case "item/delta":
		var n p.ItemDelta
		if err := json.Unmarshal(m.Params, &n); err != nil {
			return err
		}
		if n.SeqFrom != 0 && (n.SeqFrom <= s.Seq || n.SeqFrom > n.Seq) {
			return errors.New("inconsistent merged delta range")
		}
		i, ok := s.Items[n.Item]
		if !ok || i.Turn != n.Turn {
			return errors.New("delta has no matching item")
		}
		i.Text += n.Text
		if n.Output != "" {
			var detail p.ItemDetail
			if i.Detail != nil {
				detail = *i.Detail
			}
			detail.Output += n.Output
			i.Detail = &detail
		}
		s.Items[i.ID] = i
	case "approval/requested", "approval/resolved":
		var n p.ApprovalChanged
		if err := json.Unmarshal(m.Params, &n); err != nil {
			return err
		}
		if m.Method == "approval/resolved" {
			s.Resolution = &GateResolution{Seq: n.Seq, Approval: &n.Approval}
			delete(s.Approvals, n.Approval.ID)
		} else {
			s.Approvals[n.Approval.ID] = n.Approval
		}
	case "question/requested", "question/answered":
		var n p.QuestionChanged
		if err := json.Unmarshal(m.Params, &n); err != nil {
			return err
		}
		if m.Method == "question/answered" {
			s.Resolution = &GateResolution{Seq: n.Seq, Question: &n.Question}
			delete(s.Questions, n.Question.ID)
		} else {
			s.Questions[n.Question.ID] = n.Question
		}
	case "settings/updated":
		var n p.SettingsUpdated
		if err := json.Unmarshal(m.Params, &n); err != nil {
			return err
		}
		s.Language = n.Language
		if n.PicturesLocal != nil {
			s.PicturesLocal = n.PicturesLocal
		}
	case "quota/updated":
		var n p.QuotaChanged
		if err := json.Unmarshal(m.Params, &n); err != nil {
			return err
		}
		s.Quota, s.QuotaUpdate = n.Windows, &n.Change
	case "computer/updated":
		var n p.ComputerChanged
		if err := json.Unmarshal(m.Params, &n); err != nil {
			return err
		}
		s.Computer = &n.Computer
	case "auth/updated":
		var n p.AuthChanged
		if err := json.Unmarshal(m.Params, &n); err != nil {
			return err
		}
		s.AuthUpdate = &n
		s.Auth = slices.Clone(s.Auth)
		for i, a := range s.Auth {
			if a.Provider == n.Auth.Provider {
				s.Auth[i] = n.Auth
				return nil
			}
		}
		s.Auth = append(s.Auth, n.Auth)
	}
	return nil
}
