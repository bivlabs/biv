package reminders

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRemindersLocalZoneFromTZ(t *testing.T) {
	for value, want := range map[string]string{"Asia/Seoul": "Asia/Seoul", ":America/New_York": "America/New_York",
		"/usr/share/zoneinfo/Europe/Berlin": "Europe/Berlin"} {
		t.Setenv("TZ", value)
		if got, err := LocalZone(); err != nil || got != want {
			t.Fatalf("TZ=%q: %q, %v", value, got, err)
		}
	}
}

func TestRemindersLinkedZone(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "localtime")
	if err := os.Symlink("/var/db/timezone/zoneinfo/Asia/Seoul", link); err != nil {
		t.Fatal(err)
	}
	if got, err := linkedZone(link); err != nil || got != "Asia/Seoul" {
		t.Fatalf("linked zone = %q, %v", got, err)
	}
	for name, target := range map[string]string{"unknown": "/zoneinfo/Nowhere/Atlantis", "bare": "/etc/somewhere"} {
		bad := filepath.Join(dir, name)
		if err := os.Symlink(target, bad); err != nil {
			t.Fatal(err)
		}
		if _, err := linkedZone(bad); !errors.Is(err, ErrZone) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := linkedZone(plain); !errors.Is(err, ErrZone) {
		t.Fatalf("plain file: %v", err)
	}
}
