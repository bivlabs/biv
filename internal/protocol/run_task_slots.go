package protocol

import "slices"

func RunTaskSlots(set []string) map[string]int {
	if !slices.Contains(set, "work") {
		return nil
	}
	slots := map[string]int{"work": 0}
	for _, s := range LeadSlots {
		if slices.Contains(set, s.Name) {
			slots[s.Name] = 0
		}
	}
	return slots
}

func RunTaskSlotInstructions(slots []string) string {
	return " This run lists model slots for its children, so you lead the work: you settle the intent and the plan with the user," +
		" check the result against the intent and report it; the user talks only to you." +
		" Make a short change in one or two places yourself: a brief and checking its result cost more than they save." +
		" Hand multi-step execution, such as writing several files, build and test cycles or checking screens, to a child" +
		" with task_spawn: mode work, model_slot \"work\" unless a slot below fits the work better, and allow_write and" +
		" allow_exec as the work needs." + leadSlotGuide(slots) +
		" Its context carries the user's intent in their own words and the existing behavior that must stay intact. Its" +
		" instructions carry the done criteria and the evidence to return, and tell it to stop and return its evidence" +
		" instead of guessing when the same check fails twice or when it needs a decision outside the brief or an effect" +
		" that is hard to undo; only you ask the user." +
		" A fix goes to the child that made the change, with continue_run_id, so it keeps what it built; never continue a" +
		" review or checking child." +
		" When a slot cannot take a task, at its plan limit or with no signed-in route, do that work yourself; never move it" +
		" to another account or an API key." +
		" Check each child's report against the intent and report the result in your own words."
}
