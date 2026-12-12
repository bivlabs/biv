package admission

import (
	"sort"
	"time"
)

func (p *Pool) Snapshot(workspace string) (Snapshot, <-chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	snapshot := Snapshot{
		ObservedAt: time.Now(), Limits: p.limits,
		Active: []Entry{}, Waiting: []Entry{}, Recent: []Event{},
	}
	for _, r := range p.active {
		if workspace == "" || r.entry.Workspace == workspace {
			snapshot.Active = append(snapshot.Active, copyEntry(r.entry))
		}
	}
	for _, bucket := range p.workspaces {
		if workspace != "" && bucket.name != workspace {
			continue
		}
		for _, r := range bucket.pending {
			entry := copyEntry(r.entry)
			entry.Reason = p.reason(entry.Owner)
			snapshot.Waiting = append(snapshot.Waiting, entry)
		}
	}
	sort.Slice(snapshot.Active, func(i, j int) bool { return snapshot.Active[i].SlotID < snapshot.Active[j].SlotID })
	sort.Slice(snapshot.Waiting, func(i, j int) bool { return snapshot.Waiting[i].SlotID < snapshot.Waiting[j].SlotID })
	for _, event := range p.recent {
		if workspace == "" || event.Entry.Workspace == workspace {
			event.Entry = copyEntry(event.Entry)
			snapshot.Recent = append(snapshot.Recent, event)
		}
	}
	return snapshot, p.changed
}

func copyEntry(entry Entry) Entry {
	if entry.GrantedAt != nil {
		granted := *entry.GrantedAt
		entry.GrantedAt = &granted
	}
	return entry
}

func (p *Pool) record(state string, entry Entry) {
	p.sequence++
	now := time.Now()
	waitUntil := now
	if entry.GrantedAt != nil {
		waitUntil = *entry.GrantedAt
	}
	event := Event{
		Sequence: p.sequence, State: state, Entry: entry, At: now,
		WaitMilliseconds: waitUntil.Sub(entry.QueuedAt).Milliseconds(),
	}
	if len(p.recent) == 256 {
		copy(p.recent, p.recent[1:])
		p.recent[len(p.recent)-1] = event
	} else {
		p.recent = append(p.recent, event)
	}
	p.notify()
}

func (p *Pool) notify() {
	close(p.changed)
	p.changed = make(chan struct{})
}
