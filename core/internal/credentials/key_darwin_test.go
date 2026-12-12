package credentials

import (
	"bytes"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestKeyFileIsExcludedFromTimeMachine(t *testing.T) {
	v, _, _ := savedVault(t)
	value := make([]byte, 256)
	n, err := unix.Getxattr(filepath.Join(v.dir, keyFileName), backupExclusionAttr, value)
	if err != nil {
		t.Fatalf("the key file has no Time Machine exclusion: %v", err)
	}
	value = value[:n]
	if !bytes.Equal(value, backupExclusionValue) || !bytes.HasPrefix(value, []byte("bplist00")) ||
		!bytes.Contains(value, []byte("com.apple.backupd")) {
		t.Fatalf("the exclusion is not the value tmutil writes: %x", value)
	}
	if warnings(v) != "" {
		t.Fatalf("a successful exclusion warned: %s", warnings(v))
	}
}
