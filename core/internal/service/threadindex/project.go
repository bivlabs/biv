package threadindex

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	store "github.com/bivlabs/biv/core/internal/store/threadindex"
	p "github.com/bivlabs/biv/core/protocol"
)

const ProjectorVersion = 9

type continuation struct {
	Next  int64              `json:"next"`
	Items present.ItemCursor `json:"items"`
	Title string             `json:"title,omitempty"`
}

type projection struct {
	rows      store.RunRows
	items     *present.ItemStarts
	next, pos int64
	title     string
}

func ns(t time.Time) (int64, error) {
	n := t.UnixNano()
	if !time.Unix(0, n).Equal(t) {
		return 0, fmt.Errorf("time outside SQLite nanosecond range: %s", t)
	}
	return n, nil
}

func begin(run core.Run, prefix core.Prefix, prior store.Projection, after int64, lookup func(string) p.ItemKind) (*projection, error) {
	if run.ID == "" || prefix.Through > math.MaxInt64 || prefix.Through != run.Sequence {
		return nil, errors.New("invalid committed run header")
	}
	created, err := ns(run.CreatedAt)
	if err != nil {
		return nil, err
	}
	updated, err := ns(run.UpdatedAt)
	if err != nil {
		return nil, err
	}
	id := string(run.ID)
	t := store.Turn{RunID: id, ThreadID: string(run.SessionID), SessionIndex: int64(run.SessionIndex), Workspace: run.Request.Workspace,
		ParentRun: string(run.ParentRunID), CreatedNS: created, UpdatedNS: updated, State: string(run.State), Through: int64(prefix.Through)}
	var c continuation
	if after == 0 {
		prior = store.Projection{RunID: id, ThreadCreatedNS: created}
		if run.Depth == 0 && run.ParentRunID == "" {
			prior.TopLevel = 1
		}
		if f := run.Request.Fork; f != nil {
			if f.Sequence > math.MaxInt64 {
				return nil, errors.New("fork sequence exceeds SQLite integer range")
			}
			prior.ForkRun, prior.ForkSeq = string(f.RunID), int64(f.Sequence)
		}
	} else if err := json.Unmarshal(prior.Continuation, &c); err != nil {
		return nil, fmt.Errorf("decode projector continuation: %w", err)
	}
	rows := store.RunRows{Cut: store.CutRow{RunID: id, Through: t.Through, ByteEnd: prefix.ByteEnd, PrefixSHA256: prefix.SHA256[:], ProjectorVersion: ProjectorVersion}, Turn: t, Projection: prior}
	return &projection{rows: rows, items: present.ResumeItems(p.TurnID(id), c.Items, lookup), next: c.Next, pos: after, title: c.Title}, nil
}

func (s *projection) apply(e core.Event) error {
	if e.Sequence != uint64(s.pos)+1 || e.Sequence > uint64(s.rows.Cut.Through) {
		return errors.New("non-contiguous committed events")
	}
	s.pos++
	at, err := ns(e.Time)
	if err != nil {
		return err
	}
	scan := store.Scan{RunID: s.rows.Turn.RunID, Seq: s.pos, AtNS: at}
	if core.ConversationText(e) {
		scan.KindEligible = 1
	}
	if m := e.Message; m != nil {
		scan.Role, scan.ContentBytes = string(m.Role), int64(len(m.Content))
		if scan.KindEligible != 0 {
			raw, err := json.Marshal(e)
			if err != nil {
				return err
			}
			s.rows.Docs = append(s.rows.Docs, store.Doc{RunID: scan.RunID, Seq: scan.Seq,
				Content: m.Content, Folded: strings.ToLower(m.Content), RawSHA256: fmt.Sprintf("%x", sha256.Sum256(raw))})
		}
	}
	s.rows.Scans = append(s.rows.Scans, scan)
	r := &s.rows.Projection
	if e.Sequence == 1 && e.Mutation != nil && e.Mutation.Reservation != nil {
		n, err := ns(e.Mutation.Reservation.CreatedAt)
		if err != nil {
			return err
		}
		r.ThreadCreatedNS = n
	}
	if e.Sequence == 1 && s.rows.Turn.SessionIndex == 1 && r.TopLevel == 1 {
		s.title = core.FirstRequestTitle(e)
		r.Title = s.title
	}
	if e.Kind == "session_label_changed" && e.SessionLabel != nil && s.rows.Turn.SessionIndex == 1 && r.TopLevel == 1 {
		n, err := ns(e.Time)
		if err != nil {
			return err
		}
		r.Title, r.LabelRev, r.LabelNS = cmp.Or(e.SessionLabel.Label, s.title), s.pos, n
	}
	s.items.Apply(e, func(id p.ItemID, kind p.ItemKind) {
		s.rows.Items = append(s.rows.Items, store.Item{RunID: r.RunID, ItemID: string(id), Ordinal: s.next, Kind: string(kind)})
		s.next++
	})
	return nil
}

func (s *projection) finish() (store.RunRows, error) {
	if s.pos != s.rows.Cut.Through {
		return store.RunRows{}, errors.New("incomplete committed prefix")
	}
	b, err := json.Marshal(continuation{Next: s.next, Items: s.items.Cursor(), Title: s.title})
	s.rows.Projection.Continuation = b
	return s.rows, err
}

func Project(run core.Run, prefix core.Prefix, events []core.Event, lookup func(string) p.ItemKind) (store.RunRows, error) {
	s, err := begin(run, prefix, store.Projection{}, 0, lookup)
	if err != nil {
		return store.RunRows{}, err
	}
	for _, e := range events {
		if err := s.apply(e); err != nil {
			return store.RunRows{}, err
		}
	}
	return s.finish()
}
