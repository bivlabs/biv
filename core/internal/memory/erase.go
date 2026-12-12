package memory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const MaskRune = '*'

func Mask(text string) string { return strings.Repeat(string(MaskRune), utf8.RuneCountInString(text)) }

func MaskRange(text string, start, end int) string {
	runes := []rune(text)
	for i := max(0, start); i < min(len(runes), end); i++ {
		runes[i] = MaskRune
	}
	return string(runes)
}

type Redaction struct {
	Erasures []string          `json:"erasures"`
	Fields   map[string]string `json:"fields"`
	Removed  map[string][]int  `json:"removed,omitempty"`
}

func firstIndex(removed []int, i int) int {
	for _, r := range removed {
		if r <= i {
			i++
		}
	}
	return i
}

func (s *Store) Forgotten() ([]Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return nil, err
	}
	return s.forgottenLocked(), nil
}

func (s *Store) forgottenLocked() []Source {
	sources, seen := []Source{}, map[Source]bool{}
	for _, record := range s.records {
		latest := s.latest[record.Change.Key]
		if !latest.Retracted || !latest.Metadata.Typed() || !latest.Metadata.Forgotten || record.Change.Metadata == nil {
			continue
		}
		for _, source := range record.Change.Metadata.Sources {
			if !seen[source] {
				seen[source] = true
				sources = append(sources, source)
			}
		}
	}
	return sources
}

func (s *Store) Records() ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return nil, err
	}
	records := make([]Record, 0, len(s.records))
	for _, record := range s.records {
		records = append(records, record.clone())
	}
	return records, nil
}

type EraseRequest struct {
	Keys      []Key
	RequestID string
	Origin    Origin
	Requote   func(Source) (string, bool)
	Sessions  *Sessions
	erased    []Source
}

func (s *Store) Erase(ctx context.Context, request EraseRequest) ([]Entry, error) {
	if len(request.Keys) == 0 || len(request.Keys) > 64 || !safeID.MatchString(fmt.Sprintf("%s-%d", request.RequestID, len(request.Keys))) {
		return nil, fmt.Errorf("%w: an erasure names one to 64 records and a request ID", ErrInvalid)
	}
	tombstone := func(i int) receiptKey {
		return receiptKey{request.Origin.Kind, request.Origin.RunID, fmt.Sprintf("%s-%d", request.RequestID, i)}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed && s.purgeErr != nil {
		s.purgeErr = s.log.finishErase(ctx)
	}
	if err := s.available(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, found := s.receipts[tombstone(0)]; found {
		entries := make([]Entry, 0, len(request.Keys))
		for i, key := range request.Keys {
			record, ok := s.receipts[tombstone(i)]
			if !ok || record.Change.Key != key || record.Origin != request.Origin || !record.Change.Erase {
				return nil, fmt.Errorf("%w: erasure request ID reused for other records", ErrConflict)
			}
			entries = append(entries, record.entry())
		}
		return entries, nil
	}
	erased := map[Key]bool{}
	for _, key := range request.Keys {
		if err := key.validate(); err != nil {
			return nil, err
		}
		latest, exists := s.latest[key]
		switch {
		case !exists:
			return nil, ErrNotFound
		case latest.Erased:
			return nil, fmt.Errorf("%w: an erased record is final", ErrConflict)
		case erased[key]:
			return nil, fmt.Errorf("%w: an erasure names each record once", ErrInvalid)
		}
		erased[key] = true
	}
	for _, record := range s.records {
		if erased[record.Change.Key] && record.Change.Metadata != nil {
			request.erased = append(request.erased, record.Change.Metadata.AllSources()...)
		}
	}
	next := newStore(nil)
	for _, record := range s.records {
		masked, err := redactRecord(record, erased[record.Change.Key], request)
		if err != nil {
			return nil, err
		}
		next.accept(masked, len(masked.raw)+1)
	}
	entries := make([]Entry, 0, len(request.Keys))
	for i, key := range request.Keys {
		latest := next.latest[key]
		meta := latest.Metadata.clone()
		if meta.Typed() {
			meta.Forgotten = true
		}
		change := Change{Key: key, RequestID: tombstone(i).request, ExpectedRevision: latest.Revision, Retract: true,
			Erase: true, Metadata: meta, Project: latest.project}
		if err := validateChange(change, request.Origin); err != nil {
			return nil, err
		}
		if err := next.checkRevision(change); err != nil {
			return nil, err
		}
		record := Record{Revision: uint64(len(next.records) + 1), Change: change, Origin: request.Origin, Time: time.Now().UTC()}
		data, err := json.Marshal(record)
		if err != nil {
			return nil, err
		}
		record.raw = data
		next.accept(record, len(data)+1)
		entries = append(entries, record.entry())
	}
	if next.size > maxLedger {
		return nil, fmt.Errorf("%w: memory ledger limit reached", ErrConflict)
	}
	if err := s.log.replace(ctx, s.records, next.records); err != nil {
		if errors.Is(err, ErrUncertain) {
			s.broken = err
		}
		return nil, err
	}
	s.records, s.latest, s.receipts, s.projects, s.size = next.records, next.latest, next.receipts, next.projects, next.size
	s.controls, s.controlReceipts = next.controls, next.controlReceipts
	s.applicability, s.applicabilityReceipts = next.applicability, next.applicabilityReceipts
	if s.purgeErr = s.log.finishErase(ctx); s.purgeErr != nil {
		return nil, s.purgeErr
	}
	return entries, nil
}

func redactRecord(record Record, whole bool, request EraseRequest) (Record, error) {
	meta := record.Change.Metadata
	if !whole && (meta == nil || request.Requote == nil) {
		return record, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(record.raw)))
	decoder.UseNumber()
	var doc map[string]any
	if err := decoder.Decode(&doc); err != nil {
		return Record{}, fmt.Errorf("decode committed memory record: %w", err)
	}
	change, _ := doc["change"].(map[string]any)
	fields := map[string]string{}
	var prior, removed map[string][]int
	if record.Redacted != nil {
		prior = record.Redacted.Removed
	}
	set := func(holder map[string]any, name, path, value string) {
		old, _ := holder[name].(string)
		if holder == nil || old == "" || old == value {
			return
		}
		holder[name] = value
		fields[path] = fmt.Sprintf("%x", sha256.Sum256([]byte(old)))
	}
	if whole {
		set(change, "content", "/change/content", Mask(record.Change.Content))
	}
	if meta != nil {
		wire, _ := change["metadata"].(map[string]any)
		if whole {
			set(wire, "detail", "/change/metadata/detail", Mask(meta.Detail))
			set(wire, "reason", "/change/metadata/reason", Mask(meta.Reason))
		}
		requote := func(member string, list []Source) []string {
			elements, _ := wire[member].([]any)
			quotes := make([]string, len(list))
			for i, source := range list {
				quotes[i] = source.Quote
				var holder map[string]any
				if i < len(elements) {
					holder, _ = elements[i].(map[string]any)
				}
				switch {
				case source.Quote == "":
				case whole:
					quotes[i] = Mask(source.Quote)
				default:
					if quote, changed := request.Requote(source); changed && utf8.RuneCountInString(quote) == utf8.RuneCountInString(source.Quote) {
						quotes[i] = quote
					}
				}
				set(holder, "quote", fmt.Sprintf("/change/metadata/%s/%d/quote", member, firstIndex(prior[member], i)), quotes[i])
			}
			return quotes
		}
		quotes, aside := requote("sources", meta.Sources), requote("set_aside", meta.SetAside)
		var settled *Metadata
		if !whole && request.Sessions != nil {
			removed, settled = scrubPresumption(wire, meta, quotes, aside, request.erased, *request.Sessions)
		}
		if settled != nil && meta.correctionLimit() {
			set(change, "content", "/change/content", settled.liveCorrectionContent(record.Change.Content))
		} else if owner := slices.IndexFunc(meta.Sources, func(s Source) bool { return s.Speaker == "owner" && s.Quote != "" }); !whole &&
			(meta.Type == "boundary" || meta.correctionLimit()) && owner >= 0 && record.Change.Content == meta.Sources[owner].Quote {
			set(change, "content", "/change/content", quotes[owner])
		}
	}
	if len(fields) == 0 && len(removed) == 0 {
		return record, nil
	}
	redaction := Redaction{Erasures: []string{}, Fields: map[string]string{}}
	if record.Redacted != nil {
		redaction.Erasures = append(redaction.Erasures, record.Redacted.Erasures...)
		for path, digest := range record.Redacted.Fields {
			redaction.Fields[path] = digest
		}
	}
	if !slices.Contains(redaction.Erasures, request.RequestID) {
		redaction.Erasures = append(redaction.Erasures, request.RequestID)
	}
	if len(prior) > 0 || len(removed) > 0 {
		redaction.Removed = map[string][]int{}
		for member, positions := range prior {
			redaction.Removed[member] = slices.Clone(positions)
		}
		for member, positions := range removed {
			for _, i := range positions {
				redaction.Removed[member] = append(redaction.Removed[member], firstIndex(prior[member], i))
			}
			slices.Sort(redaction.Removed[member])
		}
	}
	for path, digest := range fields {
		if _, kept := redaction.Fields[path]; !kept {
			redaction.Fields[path] = digest
		}
	}
	doc["redacted"] = redaction
	data, err := json.Marshal(doc)
	if err != nil {
		return Record{}, err
	}
	var masked Record
	if err := json.Unmarshal(data, &masked); err != nil {
		return Record{}, err
	}
	if err := validateChange(masked.Change, masked.Origin); err != nil {
		return Record{}, fmt.Errorf("masked memory record no longer validates: %w", err)
	}
	return masked, nil
}
