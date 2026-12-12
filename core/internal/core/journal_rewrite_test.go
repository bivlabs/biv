package core

import "testing"

func TestAdoptRewrittenKeepsOnlyMemoryRunFields(t *testing.T) {
	failed := &journal{run: Run{State: Failed, Error: "run journal write failed", DisplayLanguage: "ko",
		Request: Request{Prompt: "Compose it"}}}
	adoptRewritten(failed, &journal{run: Run{State: Running, Request: Request{Prompt: "******* it"}}})
	if got := failed.run; got.Request.Prompt != "******* it" || got.State != Failed || got.Error != "run journal write failed" || got.DisplayLanguage != "ko" {
		t.Fatalf("after a failed write: %+v", got)
	}
	ended := &journal{run: Run{State: Completed, Error: "Compose failed", DisplayLanguage: "en"}}
	adoptRewritten(ended, &journal{run: Run{State: Completed, Error: "******* failed"}})
	if got := ended.run; got.Error != "******* failed" || got.State != Completed || got.DisplayLanguage != "en" {
		t.Fatalf("ended run: %+v", got)
	}
}
