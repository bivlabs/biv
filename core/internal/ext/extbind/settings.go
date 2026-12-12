package extbind

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/ext/plugins"
	"github.com/bivlabs/biv/core/internal/ext/trust"
)

func configFile(dir, name string) (json.RawMessage, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("missing extension data directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, err := plugins.ReadDocument(root, "ext/"+name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err = trust.DefinitionFingerprint(data); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return data, nil
}

func userDefinitions(dir string) (map[string]json.RawMessage, error) {
	raw, err := configFile(dir, "mcp.json")
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return map[string]json.RawMessage{}, nil
	}
	var obj map[string]map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	if len(obj) == 1 {
		for _, key := range []string{"mcpServers", "servers"} {
			if obj[key] != nil {
				return obj[key], nil
			}
		}
	}
	return nil, errors.New("mcp.json needs a single server definitions object")
}
func (b *Binder) pluginPins(ctx context.Context) (map[string]trust.Fingerprint, error) {
	pins := map[string]trust.Fingerprint{}
	err := b.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT name,digest FROM ext_plugin_selection`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			var digest trust.Fingerprint
			if err := rows.Scan(&name, &digest); err != nil {
				return err
			}
			pins[name] = digest
		}
		return rows.Err()
	})
	return pins, err
}

func saveConfig(dir, name string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if len(data)+1 > 1<<20 {
		return errors.New("extension configuration exceeds 1 MiB")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err = root.Mkdir("ext", 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	ext, err := root.OpenRoot("ext")
	if err != nil {
		return err
	}
	defer ext.Close()
	f, err := ext.OpenFile("."+name+".tmp-"+rand.Text(), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	tmp := filepath.Base(f.Name())
	defer ext.Remove(tmp)
	_, err = f.Write(append(data, '\n'))
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return ext.Rename(tmp, name)
}
func (b *Binder) selectPlugin(ctx context.Context, dir, source string) (plugins.Installed, error) {
	local := source
	if u, err := url.Parse(source); err == nil && u.Scheme == "file" {
		local = u.Path
	}
	if filepath.IsAbs(local) {
		src, err := filepath.EvalSymlinks(local)
		if err != nil {
			return plugins.Installed{}, err
		}
		profile, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return plugins.Installed{}, err
		}
		rel, err := filepath.Rel(profile, src)
		if err != nil {
			return plugins.Installed{}, err
		}
		if filepath.IsLocal(rel) {
			return plugins.Installed{}, errors.New("choose a plugin folder outside Biv's private data directory")
		}
	}
	p, err := plugins.Install(ctx, dir, source)
	if err != nil {
		return p, err
	}
	err = b.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO ext_plugin_selection(name,digest) VALUES(?,?) ON CONFLICT(name) DO UPDATE SET digest=excluded.digest`, p.Name, p.Digest)
		return err
	})
	return p, err
}
