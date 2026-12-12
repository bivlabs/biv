package extbind

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/mcpclient"
	"github.com/bivlabs/biv/core/internal/ext/runtimes"
	"github.com/bivlabs/biv/core/internal/ext/spend"
	"github.com/bivlabs/biv/core/internal/ext/trust"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

type Server struct {
	Config      mcpclient.Config
	ID          string
	Fingerprint trust.Fingerprint
}

type Options struct {
	HookSources func(context.Context, string) (HookSources, error)
	Resolve     func(context.Context, string) ([]Server, error)
	Tokens      mcpclient.TokenSource
	Runtimes    *runtimes.Manager
}

type Binder struct {
	db       *sqlite.DB
	trust    trust.Store
	options  Options
	connect  func(context.Context, mcpclient.Config, mcpclient.Ports) (*mcpclient.Session, error)
	mu       sync.Mutex
	active   map[string]chan struct{}
	configMu sync.Mutex
	spend    *spend.Ledger
}

//go:embed migrations/*.sql plugin_migrations/*.sql
var migrations embed.FS

func MigratePluginSelection(ctx context.Context, db *sqlite.DB) error {
	selected, err := fs.Sub(migrations, "plugin_migrations")
	if err != nil {
		return err
	}
	return sqlite.MigrateSet(ctx, db, "ext_plugins", selected)
}

func Open(ctx context.Context, db *sqlite.DB, options Options) (*Binder, error) {
	decisions, err := trust.OpenSQL(ctx, db)
	if err != nil {
		return nil, err
	}
	scripts, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return nil, err
	}
	if err := sqlite.MigrateSet(ctx, db, "ext_offers", scripts); err != nil {
		return nil, err
	}
	if err := MigratePluginSelection(ctx, db); err != nil {
		return nil, err
	}
	ledger, err := spend.Open(ctx, db, time.Now, time.Local)
	if err != nil {
		return nil, err
	}
	return &Binder{db: db, trust: decisions, options: options, connect: mcpclient.Connect, active: make(map[string]chan struct{}), spend: ledger}, nil
}

func (b *Binder) Offer(ctx context.Context, s extport.Scope, id string) ([]extport.Tool, string, error) {
	if s.HookLoader != b {
		if _, err := b.review(ctx, s, false); err != nil {
			return nil, "", err
		}
	}
	var data []byte
	var list []extport.Tool
	if id != "" {
		err := b.db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT tools FROM ext_offer_snapshots WHERE thread=? AND digest=?`, s.Thread, id).Scan(&data)
		})
		if err != nil {
			return nil, "", fmt.Errorf("read outside tool snapshot: %w", err)
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != id {
			return nil, "", fmt.Errorf("outside tool snapshot digest mismatch")
		}
		if err := json.Unmarshal(data, &list); err != nil {
			return nil, "", err
		}
		return list, id, nil
	}
	discover, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	list, err := b.discover(discover, s)
	if err != nil {
		return nil, "", err
	}
	data, err = json.Marshal(list)
	if err != nil {
		return nil, "", err
	}
	id = fmt.Sprintf("%x", sha256.Sum256(data))
	err = b.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO ext_offer_snapshots(thread,digest,tools) VALUES(?,?,?) ON CONFLICT(thread,digest) DO NOTHING`, s.Thread, id, data)
		return err
	})
	return list, id, err
}
