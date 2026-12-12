package picturepath

import (
	"slices"
	"testing"
)

func TestPaths(t *testing.T) {
	t.Setenv("HOME", "/home/person")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, tc := range []struct {
		paste string
		want  []string
	}{
		{"/tmp/a.png", []string{"/tmp/a.png"}},
		{"  /tmp/a.PNG\n", []string{"/tmp/a.PNG"}},
		{`/tmp/My\ Shot.png`, []string{"/tmp/My Shot.png"}},
		{`'/tmp/My Shot.jpg'`, []string{"/tmp/My Shot.jpg"}},
		{`"/tmp/My \"Shot\".jpeg"`, []string{`/tmp/My "Shot".jpeg`}},
		{"file:///tmp/My%20Shot.webp", []string{"/tmp/My Shot.webp"}},
		{"file://localhost/tmp/a.gif", []string{"/tmp/a.gif"}},
		{"~/Desktop/a.png", []string{"/home/person/Desktop/a.png"}},
		{`/tmp/a.png /tmp/b\ c.heic`, []string{"/tmp/a.png", "/tmp/b c.heic"}},
		{"/tmp/a.png\n/tmp/b.jpg", []string{"/tmp/a.png", "/tmp/b.jpg"}},
		{"/tmp/a.png\t/tmp/b.jpg", []string{"/tmp/a.png", "/tmp/b.jpg"}},
		{"/tmp/a.png\r/tmp/b.jpg", []string{"/tmp/a.png", "/tmp/b.jpg"}},
		{"/tmp/a.png\r\n/tmp/b.jpg\r\n", []string{"/tmp/a.png", "/tmp/b.jpg"}},
		{`/tmp/Screenshot\ 2026-12-08\ at\ 10.11.12` + "\u202f" + `PM.png`, []string{"/tmp/Screenshot 2026-12-08 at 10.11.12\u202fPM.png"}},
		{"/tmp/a\u202fPM.png /tmp/b\u00a0c.jpg", []string{"/tmp/a\u202fPM.png", "/tmp/b\u00a0c.jpg"}},
		{"", nil},
		{"look at /tmp/a.png", nil},
		{"/tmp/a.png please", nil},
		{"/tmp/notes.txt", nil},
		{"/tmp/a.png /tmp/notes.txt", nil},
		{"tmp/a.png", nil},
		{"~other/a.png", nil},
		{"file://server/tmp/a.png", nil},
		{"file:///tmp/a.png?x=1", nil},
		{"https://example.com/a.png", nil},
		{`'/tmp/a.png`, nil},
		{`/tmp/a.png\`, nil},
	} {
		if got := Paths(tc.paste); !slices.Equal(got, tc.want) {
			t.Errorf("Paths(%q) = %q, want %q", tc.paste, got, tc.want)
		}
	}
}

func TestTaken(t *testing.T) {
	for path, want := range map[string]bool{
		"/a.png": true, "/a.JPG": true, "/a.jpeg": true, "/a.gif": true, "/a.webp": true,
		"/a.heic": false, "/a.tiff": false, "/a.svg": false, "/a.txt": false,
	} {
		if got := Taken(path); got != want {
			t.Errorf("Taken(%q) = %v, want %v", path, got, want)
		}
	}
}
