package credentials

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"time"
)

type MCPCredential struct {
	Resource     string    `json:"resource"`
	TokenURL     string    `json:"token_endpoint"`
	ClientID     string    `json:"client_id"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
	Kind         string    `json:"kind,omitempty"`
}

const MCPKey = "key"

func mcpRecordName(resource string) string {
	sum := sha256.Sum256([]byte(resource))
	return fmt.Sprintf("mcp-%x.credential", sum[:8])
}

func (v *Vault) LoadMCP(ctx context.Context, resource string) (record MCPCredential, err error) {
	if err := ctx.Err(); err != nil {
		return record, err
	}
	root, err := v.open(false)
	if err != nil {
		return record, err
	}
	defer closeInto(&err, root)
	name := mcpRecordName(resource)
	f, err := privateFile(root, name, 0)
	if err != nil {
		return record, err
	}
	defer closeInto(&err, f)
	data, err := io.ReadAll(io.LimitReader(f, maxRecordSize+1))
	if err != nil || !validEnvelope(data) {
		return record, errRecord
	}
	key, err := readKeyFile(root)
	if errors.Is(err, fs.ErrNotExist) {
		return record, errKeyMissing
	}
	if err != nil {
		return record, err
	}
	defer clear(key)
	aead, err := recordCipher(key)
	if err != nil {
		return record, err
	}
	plain, err := aead.Open(nil, nil, data[len(recordHeader):], recordBinding(root, name))
	if err != nil {
		return record, errRecord
	}
	defer clear(plain)
	if err := json.Unmarshal(plain, &record); err != nil || record.Resource != resource {
		return MCPCredential{}, errRecord
	}
	canonical, err := record.encode()
	defer clear(canonical)
	if err != nil || !bytes.Equal(plain, canonical) {
		return MCPCredential{}, errRecord
	}
	return record, nil
}

func (r MCPCredential) encode() ([]byte, error) {
	key := r.Kind == MCPKey && r.ClientID == "" && r.TokenURL == "" && r.RefreshToken == ""
	if r.Resource == "" || r.AccessToken == "" || !key && (r.Kind != "" || r.ClientID == "" || r.TokenURL == "") {
		return nil, errRecord
	}
	b, err := json.Marshal(r)
	if err != nil || len(b)+len(recordHeader)+28 > maxRecordSize {
		clear(b)
		return nil, errRecord
	}
	return b, nil
}

func (v *Vault) SaveMCP(ctx context.Context, record MCPCredential) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	plain, err := record.encode()
	if err != nil {
		return err
	}
	defer clear(plain)
	root, err := v.open(true)
	if err != nil {
		return err
	}
	defer closeInto(&err, root)
	lock, err := lockVault(root)
	if err != nil {
		return err
	}
	defer closeInto(&err, lock)
	name := mcpRecordName(record.Resource)
	if _, err := recordExists(root, name); err != nil {
		return err
	}
	key, err := readKeyFile(root)
	if errors.Is(err, fs.ErrNotExist) {
		records, err := recordFiles(root)
		if err != nil {
			return err
		}
		if len(records) != 0 {
			return errKeyMissing
		}
		key, err = v.masterKey(ctx, root, true)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	defer clear(key)
	aead, err := recordCipher(key)
	if err != nil {
		return err
	}
	data := append([]byte(recordHeader), aead.Seal(nil, nil, plain, recordBinding(root, name))...)
	return replaceRecord(ctx, root, name, data)
}
