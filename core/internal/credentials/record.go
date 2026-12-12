package credentials

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/provider"
)

const (
	recordHeader  = "BIV\x00\x01"
	maxRecordSize = 1 << 20
)

var errRecord = errors.New("invalid encrypted credential record")

func recordName(name provider.Name, mode provider.AuthMode) (string, error) {
	switch name {
	case provider.OpenAI, provider.Anthropic:
	default:
		return "", fmt.Errorf("unsupported credential provider: %w", provider.ErrInvalidInput)
	}
	switch mode {
	case provider.APIKey, provider.OAuth:
	default:
		return "", fmt.Errorf("unsupported credential mode: %w", provider.ErrInvalidInput)
	}
	return string(name) + "-" + string(mode) + ".credential", nil
}

func encodeCredential(c provider.Credential) ([]byte, error) {
	if strings.TrimSpace(c.AccessToken) == "" || !utf8.ValidString(c.AccessToken) ||
		!utf8.ValidString(c.RefreshToken) || !utf8.ValidString(c.AccountID) || !utf8.ValidString(c.AccountLabel) {
		return nil, fmt.Errorf("invalid credential fields: %w", provider.ErrInvalidInput)
	}
	switch c.Mode {
	case provider.APIKey:
		if c.RefreshToken != "" || c.AccountID != "" || c.AccountLabel != "" || !c.ExpiresAt.IsZero() {
			return nil, fmt.Errorf("API key contains OAuth fields: %w", provider.ErrInvalidInput)
		}
	case provider.OAuth:
	default:
		return nil, fmt.Errorf("unsupported credential mode: %w", provider.ErrInvalidInput)
	}
	data, err := json.Marshal(c)
	if err != nil || len(data)+len(recordHeader)+28 > maxRecordSize {
		return nil, fmt.Errorf("credential cannot be encoded within limit: %w", provider.ErrInvalidInput)
	}
	return data, nil
}

func vaultID(root *os.Root) string {
	sum := sha256.Sum256([]byte(root.Name()))
	return hex.EncodeToString(sum[:])
}

func recordBinding(root *os.Root, file string) []byte {
	return []byte(recordHeader + vaultID(root) + "\x00" + file)
}

func recordCipher(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errors.New("invalid vault master key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, failure("initialize vault cipher", err)
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	return aead, failure("initialize vault authentication", err)
}

func validEnvelope(data []byte) bool {
	return len(data) >= len(recordHeader)+28 && len(data) <= maxRecordSize &&
		bytes.HasPrefix(data, []byte(recordHeader))
}

func decodeRecord(key, binding, data []byte) (provider.Credential, error) {
	var credential provider.Credential
	aead, err := recordCipher(key)
	if err != nil {
		return credential, err
	}
	plain, err := aead.Open(nil, nil, data[len(recordHeader):], binding)
	if err != nil {
		return credential, errRecord
	}
	defer clear(plain)
	if err := json.Unmarshal(plain, &credential); err != nil {
		return provider.Credential{}, errRecord
	}
	canonical, err := encodeCredential(credential)
	defer clear(canonical)
	if err != nil || !bytes.Equal(canonical, plain) {
		return provider.Credential{}, errRecord
	}
	if !bytes.HasSuffix(binding, []byte("-"+string(credential.Mode)+".credential")) {
		return provider.Credential{}, errRecord
	}
	return credential, nil
}
