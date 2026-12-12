package drafts

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/store/legacyio"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

type LegacyReport = legacyio.Report
type Legacy struct{ data *map[string]document }

var ErrImportConflict = errors.New("drafts import conflict")

func legacyFilename(key Key) string {
	encoded, _ := json.Marshal(key)
	return fmt.Sprintf("%x.json", sha256.Sum256(encoded))
}

func private(info os.FileInfo) error {
	if info.Mode().Perm()&0077 != 0 {
		return ErrInvalid
	}
	return nil
}

func ReadLegacy(dir string) (Legacy, LegacyReport, error) {
	return ReadLegacySource(legacyio.Named(dir))
}

func ReadLegacySource(source legacyio.Path) (Legacy, LegacyReport, error) {
	r := legacyio.NewReport()
	f, err := source.Directory(private)
	if errors.Is(err, os.ErrNotExist) {
		r.Missing = true
		return Legacy{}, r, nil
	}
	if err != nil {
		return Legacy{}, r, errors.Join(ErrInvalid, err)
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err != nil {
		return Legacy{}, r, err
	}
	docs := map[string]document{}
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			return Legacy{}, r, fmt.Errorf("%w: non-regular draft entry %s", ErrInvalid, entry.Name())
		}
		if filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".json")
		digest, err := hex.DecodeString(name)
		if err != nil || len(digest) != sha256.Size || name != hex.EncodeToString(digest) {
			return Legacy{}, r, fmt.Errorf("%w: unexpected draft filename %s", ErrInvalid, entry.Name())
		}
		raw, err := legacyio.ReadAt(f, entry.Name(), &r, 8<<20, private)
		if err != nil {
			return Legacy{}, r, errors.Join(ErrInvalid, err)
		}
		doc, err := decodeDraft(raw, nil)
		if err != nil {
			return Legacy{}, r, err
		}
		if doc.Draft.Key.Validate() != nil || entry.Name() != legacyFilename(doc.Draft.Key) {
			return Legacy{}, r, fmt.Errorf("%w: draft filename does not match key", ErrInvalid)
		}
		docs[entry.Name()] = doc
		r.Counts["receipts"] += len(doc.Receipts)
	}
	r.Counts["drafts"] = len(docs)
	return Legacy{&docs}, r, nil
}

func legacySQL(ctx context.Context, tx *sql.Tx) (map[string]document, bool, error) {
	docs := map[string]document{}
	rows, err := tx.QueryContext(ctx, `SELECT workspace,session_id,active FROM drafts_current`)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var k Key
		var active bool
		if err := rows.Scan(&k.Workspace, &k.SessionID, &active); err != nil {
			return nil, false, err
		}
		r, err := readCurrent(ctx, tx, k)
		if err != nil {
			return nil, false, err
		}
		if r.active() != active {
			return nil, false, fmt.Errorf("%w: active flag for %s", ErrInvalid, legacyFilename(k))
		}
		docs[legacyFilename(k)] = document{Version: 1, Draft: r}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	rs, err := tx.QueryContext(ctx, `SELECT workspace,session_id,request_id,revision,updated_at,digest FROM drafts_receipts ORDER BY sequence`)
	if err != nil {
		return nil, false, err
	}
	defer rs.Close()
	for rs.Next() {
		var s savedReceipt
		var stamp string
		if err := rs.Scan(&s.Workspace, &s.SessionID, &s.RequestID, &s.Revision, &stamp, &s.Digest); err != nil {
			return nil, false, err
		}
		s.UpdatedAt, err = time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			return nil, false, err
		}
		key := legacyFilename(s.Key)
		doc := docs[key]
		doc.Receipts = append(doc.Receipts, s)
		docs[key] = doc
	}
	return docs, len(docs) == 0, rs.Err()
}

func insertLegacy(ctx context.Context, tx *sql.Tx, docs map[string]document) error {
	for _, doc := range docs {
		if err := writeCurrent(ctx, tx, doc.Draft); err != nil {
			return err
		}
		for _, r := range doc.Receipts {
			if err := appendReceipt(ctx, tx, r); err != nil {
				return err
			}
		}
	}
	return nil
}

func ImportLegacy(ctx context.Context, db *sqlite.DB, l Legacy) error {
	if l.data == nil {
		return nil
	}
	if err := sqlite.MigrateSet(ctx, db, "drafts", migrations); err != nil {
		return err
	}
	return legacyio.ImportSnapshot(ctx, db, "drafts", l.data, ErrImportConflict, legacySQL, insertLegacy)
}

func CompareLegacy(ctx context.Context, db *sqlite.DB, l Legacy) ([]legacyio.Difference, error) {
	diff, err := legacyio.CompareSnapshot(ctx, db, "drafts", l.data, legacySQL)
	if err != nil || len(diff) > 0 || l.data == nil {
		return diff, err
	}
	s := &SQLiteStore{db}
	for name, doc := range *l.data {
		got, err := s.Get(ctx, doc.Draft.Key)
		if err != nil {
			return nil, err
		}
		fields, err := legacyio.Differences(doc.Draft, got)
		if err != nil {
			return nil, err
		}
		for _, v := range fields {
			v.Path = name + v.Path
			diff = append(diff, v)
		}
	}
	return diff, nil
}
