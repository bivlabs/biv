package gate

import (
	"testing"

	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/protocol"
)

func TestClassPolicyAndWireEffect(t *testing.T) {
	p := Policy{ApprovalPolicy: "guarded"}
	for _, row := range []struct {
		classes  []string
		handling string
		effect   protocol.Effect
	}{
		{[]string{"git_push", "publish", "deploy", "remote_write"}, "ask", protocol.EffectOutbound},
		{[]string{"delete_recursive", "delete_outside", "overwrite_outside", "discard_changes"}, "ask", protocol.EffectIrreversible},
		{[]string{"credential_access", "permissions_outside", "shell_startup", "scheduled_job", "download_to_shell"}, "ask", protocol.EffectUnknown},
		{[]string{"network", "write_outside", "git_local", "git_rewrite", "install_local", "install_machine", "keep_process", "opaque"}, "run", protocol.EffectUnknown},
	} {
		for _, class := range row.classes {
			t.Run(class, func(t *testing.T) {
				h, d := p.decide(false, tools.Assessment{Actions: []tools.Action{{Class: class}}})
				if h != row.handling || (d != nil) != (h == "ask") || Effect(d) != row.effect {
					t.Errorf("%s: %s, danger %v, effect %s", class, h, d, Effect(d))
				}
			})
		}
	}
	for _, first := range []string{"credential_access", "discard_changes"} {
		d := tools.Danger{Action: tools.Action{Class: first, Sends: true}}
		if got := Effect(&d); got != protocol.EffectOutbound {
			t.Errorf("Sends on %s: %s", first, got)
		}
	}
	a := tools.Assessment{Actions: []tools.Action{{Class: "network"}, {Class: "delete_recursive"}, {Class: "credential_access", Sends: true}}}
	_, d := p.decide(true, a)
	if d == nil || d.More != 1 || Effect(d) != protocol.EffectIrreversible {
		t.Fatalf("mixed danger: %+v", d)
	}
	if _, generic := (Policy{ApprovalPolicy: "ask"}).decide(true, a); generic != nil || Effect(generic) != protocol.EffectUnknown {
		t.Fatalf("generic ask: %+v", generic)
	}
}
