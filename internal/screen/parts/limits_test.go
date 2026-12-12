package parts

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestResetTime(t *testing.T) {
	kst := time.FixedZone("KST", 9*3600)
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			f := Frame{Copy: c}

			if got := ResetTime(c, time.Time{}, now); got != "" {
				t.Errorf("ResetTime(zero) = %q, want empty", got)
			}

			sameMin := time.Date(2026, 12, 7, 23, 55, 0, 0, time.UTC)
			if got := ResetTime(c, sameMin, now); got != "23:55" || got != f.resetTime(sameMin, now) {
				t.Errorf("same-day minute ResetTime = %q (frame %q), want %q", got, f.resetTime(sameMin, now), "23:55")
			}

			sameHour := time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)
			wantHour := fmt.Sprintf(c.Footer.Hour, 14)
			if got := ResetTime(c, sameHour, now); got != wantHour || got != f.resetTime(sameHour, now) {
				t.Errorf("same-day exact hour ResetTime = %q (frame %q), want %q", got, f.resetTime(sameHour, now), wantHour)
			}

			otherDay := time.Date(2026, 12, 8, 20, 55, 0, 0, time.UTC)
			gotOther := ResetTime(c, otherDay, now)
			day, clock, ok := strings.Cut(gotOther, " ")
			if !ok || day == "" || clock != "20:55" || gotOther != f.resetTime(otherDay, now) {
				t.Errorf("other-day ResetTime = %q (frame %q), want '<weekday> 20:55'", gotOther, f.resetTime(otherDay, now))
			}
			if !c.Usage.Korean && day != otherDay.Format("Mon") {
				t.Errorf("en weekday = %q, want %q", day, otherDay.Format("Mon"))
			}

			nowKST := time.Date(2026, 12, 7, 11, 0, 0, 0, kst)
			resetUTC := time.Date(2026, 12, 7, 5, 30, 0, 0, time.UTC)
			if got := ResetTime(c, resetUTC, nowKST); got != "14:30" {
				t.Errorf("KST ResetTime = %q, want %q", got, "14:30")
			}
		})
	}

	other := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	if ko, en := ResetTime(Words("ko"), other, now), ResetTime(Words("en"), other, now); ko == en {
		t.Errorf("expected localized weekday difference, both gave %q", ko)
	}
}
