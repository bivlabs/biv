package core

func V1RecordsWriteJournalForTest(path string, run Run, events []Event) (err error) {
	j, err := openJournal(path)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := j.close(); err == nil {
			err = closeErr
		}
	}()
	run.State = Running
	if err := j.append(Event{Kind: "state", Run: &run}); err != nil {
		return err
	}
	for _, event := range events {
		if err := j.append(event); err != nil {
			return err
		}
	}
	run.State = Completed
	return j.append(Event{Kind: "state", Run: &run})
}

func V1RecordsDeliveredTokensForTest(directory string) []string { return deliveredTokens(directory) }
