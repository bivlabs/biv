package cli

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestSetupLanguage(t *testing.T) {
	for _, tc := range []struct {
		name, system, apple, lc, lang, want string
	}{
		{"first Korean", "darwin", "(\n    \"ko-KR\",\n    en\n)", "C", "", "ko"},
		{"not the second preference", "darwin", "(en, \"ko-KR\")", "", "ko", "en"},
		{"failed defaults", "darwin", "", "", "ko_KR.UTF-8", "ko"},
		{"empty list", "darwin", "(\n)", "ko_KR", "en", "ko"},
		{"locale override", "linux", "", "en_US", "ko_KR", "en"},
		{"no locale", "linux", "", "", "", "en"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			run := func(_ context.Context, name string, args ...string) ([]byte, error) {
				called = true
				if name != "/usr/bin/defaults" || !slices.Equal(args, []string{"read", "-g", "AppleLanguages"}) {
					t.Fatalf("unexpected command: %s %v", name, args)
				}
				if tc.apple == "" {
					return nil, errors.New("defaults unavailable")
				}
				return []byte(tc.apple), nil
			}
			getenv := func(k string) string { return map[string]string{"LC_ALL": tc.lc, "LANG": tc.lang}[k] }
			if got := setupLanguage(t.Context(), tc.system, run, getenv); got != tc.want || called != (tc.system == "darwin") {
				t.Fatalf("language=%q command called=%t", got, called)
			}
		})
	}
}

func TestSetupLanguageToldByTheInstaller(t *testing.T) {
	for told, want := range map[string]string{"ko": "ko", "ko_KR": "ko", "en": "en", "fr": "en"} {
		run := func(context.Context, string, ...string) ([]byte, error) {
			t.Fatal("read the computer's language although it was told")
			return nil, nil
		}
		other := map[string]string{"ko": "en_US", "en": "ko_KR"}[want]
		getenv := func(k string) string {
			return map[string]string{talkLanguage: told, "LC_ALL": other, "LANG": other}[k]
		}
		if got := setupLanguage(t.Context(), "darwin", run, getenv); got != want {
			t.Fatalf("told %q: %q", told, got)
		}
	}
}
