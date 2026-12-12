package rpc_test

import (
	"context"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
)

type answerRecording struct{ provider.Backend }

func (answerRecording) Complete(context.Context, provider.Input, func(string) error) (provider.Turn, error) {
	return provider.Turn{Text: "A short answer."}, nil
}

func TestRecordedInteractiveProtocolTurn(t *testing.T) {
	r := newRecording(t, bootRecording(t, recordingDir(t), answerRecording{}, flowCredentials{}, flowSettings{lang: present.English, interactive: true}))
	r.run(t, "interactive-turn")
	runs := r.engine.List()
	if len(runs) != 1 || runs[0].Request.Loop.Version != 1 || runs[0].State != core.Completed {
		t.Fatal("recording must admit and complete one interactive turn")
	}
}
