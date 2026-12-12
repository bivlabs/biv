package core

func (j *journal) finishSkillSelection() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.finishSkillSelectionLocked()
}

func (j *journal) finishSkillSelectionLocked() error {
	if j.run.State != Running || j.run.Request.AutoSkills == nil || j.index.skillSelectionCalls != 0 {
		return nil
	}
	sequence := j.index.first("skill_selection", "prepared")
	if sequence == 0 {
		return nil
	}
	event, err := j.eventLocked(sequence)
	if err != nil {
		return err
	}
	prepared := event.SkillSelection
	if len(prepared.Candidates) == 0 {
		return nil
	}
	receipt := SkillSelection{Outcome: "not-used", MaxCalls: prepared.MaxCalls, MaxBytes: prepared.MaxBytes}
	_, err = j.appendLocked(Event{Kind: "skill_selection", SkillSelection: &receipt})
	return err
}
