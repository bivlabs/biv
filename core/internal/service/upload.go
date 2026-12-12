package service

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"io/fs"
	"sync"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	p "github.com/bivlabs/biv/core/protocol"
)

//go:embed upload_migrations/*.sql
var uploadMigrations embed.FS

type Uploads struct {
	threads *Threads
	db      *sqlite.DB
	mu      sync.Mutex
	live    map[string]*uploadBinding
}

type uploadBinding struct {
	digest string
	users  int
}

func NewUploads(ctx context.Context, threads *Threads, db *sqlite.DB) (*Uploads, error) {
	scripts, err := fs.Sub(uploadMigrations, "upload_migrations")
	if err != nil {
		return nil, err
	}
	if err := sqlite.MigrateSet(ctx, db, "uploads", scripts); err != nil {
		return nil, err
	}
	return &Uploads{threads: threads, db: db, live: make(map[string]*uploadBinding)}, nil
}

func (u *Uploads) Workspace(ctx context.Context, who control.Principal, thread p.ThreadID) (string, error) {
	if err := require(who, "submit"); err != nil {
		return "", err
	}
	if err := require(who, "write"); err != nil {
		return "", err
	}
	s := u.threads
	cat := s.catalog()
	if _, err := s.lineage(ctx, who, cat, thread); err != nil {
		return "", err
	}
	ws := cat.empty[thread].workspace
	if own := cat.groups[thread]; len(own) != 0 {
		ws = own[len(own)-1].Request.Workspace
	}
	return ws, s.Images(ctx, who, ws, nil)
}

func (u *Uploads) Claim(ctx context.Context, who control.Principal, q p.BlobUploadParams) (core.MutationRecord, bool, func(), error) {
	m, release, err := u.threads.mutation(who, "blob/upload", q.RequestKey, q)
	if err != nil {
		return m, false, nil, err
	}
	defer release()
	u.mu.Lock()
	b := u.live[m.Key]
	if b == nil {
		b = &uploadBinding{digest: m.Digest}
		u.live[m.Key] = b
	}
	if b.digest != m.Digest {
		u.mu.Unlock()
		return m, false, nil, core.ErrConflict
	}
	b.users++
	u.mu.Unlock()
	unbind := func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		b.users--
		if b.users == 0 {
			delete(u.live, m.Key)
		}
	}
	var found bool
	err = u.db.Read(ctx, func(tx *sql.Tx) error {
		var digest string
		err := tx.QueryRowContext(ctx, `SELECT digest FROM upload_receipts WHERE key = ?`, m.Key).Scan(&digest)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err == nil {
			if digest != m.Digest {
				return core.ErrConflict
			}
			found = true
		}
		return err
	})
	if found || err != nil {
		unbind()
		return m, found, nil, err
	}
	return m, false, unbind, nil
}

func (u *Uploads) Finish(ctx context.Context, who control.Principal, ws string, q p.BlobUploadParams, data []byte, receipts map[string]string) error {
	if int64(len(data)) != q.Size || hash(data) != q.SHA256 {
		return images.ErrInvalid
	}
	if ref, err := images.Inspect(data); err != nil || ref.MediaType != q.Type {
		return images.ErrInvalid
	}
	return who.Commit(ctx, func() error {
		return u.db.Write(ctx, func(tx *sql.Tx) error {
			for key, digest := range receipts {
				r, err := tx.ExecContext(ctx, `INSERT INTO upload_receipts(key,digest) VALUES(?,?)
					ON CONFLICT(key) DO UPDATE SET digest=excluded.digest WHERE digest=excluded.digest`, key, digest)
				if err != nil {
					return err
				}
				n, err := r.RowsAffected()
				if err != nil {
					return err
				}
				if n != 1 {
					return core.ErrConflict
				}
			}
			_, err := u.threads.Engine.Images.PutScoped(ctx, ws, "", data)
			return err
		})
	})
}
