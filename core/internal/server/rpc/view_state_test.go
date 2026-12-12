package rpc

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
)

func TestStateReadingsShareSnapshotAndReplayCut(t *testing.T) {
	v := newView("start", nil)
	a := p.AuthState{Provider: "one", State: p.SignedOut}
	b := p.AuthState{Provider: "two", State: p.SignedIn}
	if err := PublishState(nil, a); err != nil {
		t.Fatal(err)
	}
	when := time.Unix(100, 0).UTC()
	a.ExpiresAt = new(when)
	quota := p.QuotaResult{Windows: []p.QuotaWindow{{Provider: "two", UsedPercent: 50, ResetsAt: new(when)}}}
	computer := p.Computer{Available: true}
	for _, err := range []error{PublishState(v, a), PublishState(v, b), PublishState(v, quota), PublishState(v, computer)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	before := v.snapshotLocked()
	a.State = p.SignedIn
	*a.ExpiresAt = when.Add(time.Hour)
	quota.Windows[0].UsedPercent = 70
	*quota.Windows[0].ResetsAt = when.Add(time.Hour)
	computer.Active = true
	for _, err := range []error{PublishState(v, a), PublishState(v, quota), PublishState(v, computer)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(before.Auth) != 2 || before.Auth[0].State != p.SignedOut || !before.Auth[0].ExpiresAt.Equal(when) || before.Computer == nil || before.Computer.Active ||
		len(before.Quota) != 1 || before.Quota[0].UsedPercent != 50 || !before.Quota[0].ResetsAt.Equal(when) {
		t.Fatalf("later readings changed a previous snapshot: %+v", before)
	}
	if err := PublishState(v, p.QuotaResult{Windows: []p.QuotaWindow{{UsedPercent: math.NaN()}}}); err == nil {
		t.Fatal("an unencodable reading was published")
	}
	after := v.snapshotLocked()
	if !reflect.DeepEqual(after.Auth, []p.AuthState{a, b}) || after.Computer == nil || *after.Computer != computer ||
		len(after.Quota) != 1 || after.Quota[0].UsedPercent != 70 {
		t.Fatalf("snapshot does not match latest published readings: %+v", after)
	}
	missed, ok := v.ring.after(4, v.head)
	if !ok || len(missed) != 3 {
		t.Fatalf("replay from cut 4: %d frames, head=%d, ok=%v", len(missed), v.head, ok)
	}
	for i, want := range []struct {
		method string
		params any
	}{
		{"auth/updated", p.AuthChanged{Change: p.Change{Seq: 5}, Auth: a}},
		{"quota/updated", p.QuotaChanged{Change: p.Change{Seq: 6}, Windows: quota.Windows}},
		{"computer/updated", p.ComputerChanged{Change: p.Change{Seq: 7}, Computer: computer}},
	} {
		data, err := json.Marshal(want.params)
		if err != nil {
			t.Fatal(err)
		}
		msg, fault := p.Decode(missed[i].line)
		if fault != nil || msg.Method != want.method || string(msg.Params) != string(data) {
			t.Errorf("frame %d: %s; want %s %s", i, missed[i].line, want.method, data)
		}
	}
}
