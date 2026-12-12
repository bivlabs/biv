package drafts

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/images"
)

const (
	maxReceipts = 32
	maxActive   = 128
)

type preparedChange struct {
	Change
	digest string
}

func prepare(change Change) (preparedChange, error) {
	if err := change.Key.Validate(); err != nil {
		return preparedChange{}, err
	}
	if !safeID.MatchString(change.RequestID) || len(change.Text) > MaxText || !utf8.ValidString(change.Text) {
		return preparedChange{}, ErrInvalid
	}
	if change.Intent != nil {
		if change.ClearIntent || change.Intent.Validate() != nil {
			return preparedChange{}, ErrInvalid
		}
		copy := *change.Intent
		change.Intent = &copy
	}
	if change.Images != nil {
		if err := images.ValidateSelection(*change.Images); err != nil {
			return preparedChange{}, errors.Join(ErrInvalid, err)
		}
		copy := append([]images.Ref{}, (*change.Images)...)
		change.Images = &copy
	}
	encoded, err := json.Marshal(change)
	if err != nil {
		return preparedChange{}, err
	}
	return preparedChange{change, fmt.Sprintf("%x", sha256.Sum256(encoded))}, nil
}

func (c preparedChange) replay(prior savedReceipt) (Receipt, error) {
	if prior.Digest != c.digest {
		return Receipt{}, fmt.Errorf("%w: request ID reused with different content", ErrConflict)
	}
	return prior.Receipt, nil
}

func (c preparedChange) next(current Record) (Record, savedReceipt, error) {
	if current.Revision != c.ExpectedRevision || current.Revision == math.MaxUint64 {
		return Record{}, savedReceipt{}, ErrConflict
	}
	next := current
	next.Text = c.Text
	if c.Images != nil {
		next.Images = *c.Images
	}
	if c.ClearIntent {
		next.Intent = nil
	} else if c.Intent != nil {
		next.Intent = c.Intent
	}
	next.Revision++
	next.UpdatedAt = time.Now().UTC()
	receipt := Receipt{Key: c.Key, RequestID: c.RequestID, Revision: next.Revision, UpdatedAt: next.UpdatedAt}
	return next, savedReceipt{Receipt: receipt, Digest: c.digest}, nil
}

func (r Record) active() bool {
	return r.Text != "" || len(r.Images) > 0 || r.Intent != nil
}

func checkCapacity(count int) error {
	if count >= maxActive {
		return fmt.Errorf("%w: %d non-empty drafts already exist; clear an unused draft", ErrConflict, maxActive)
	}
	return nil
}
