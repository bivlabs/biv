package parts

import (
	"strings"
	"testing"
	"time"
)

func TestStepClock(t *testing.T) {
	at := time.Date(2026, 12, 7, 12, 0, 1, 0, time.UTC)
	wantClock := at.Local().Format(time.TimeOnly)

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			if c.Detail.UnderSecond == "" {
				t.Fatalf("empty Detail.UnderSecond in %q", lang)
			}
			lower := strings.ToLower(c.Detail.UnderSecond)
			for _, bad := range []string{"엔진", "engine", "에이전트", "agent", "주인님", "비브", "$", "₩", "€", "£", "¥"} {
				if strings.Contains(lower, bad) {
					t.Errorf("forbidden term %q in %q Detail.UnderSecond %q", bad, lang, c.Detail.UnderSecond)
				}
			}

			for _, d := range []time.Duration{-time.Second, 0, 250 * time.Millisecond, 5 * time.Second} {
				if got := StepClock(c, time.Time{}, d); got != "" {
					t.Errorf("StepClock(zero, %v) = %q, want empty", d, got)
				}
			}

			for _, d := range []time.Duration{-5 * time.Second, -time.Millisecond, 0} {
				if got := StepClock(c, at, d); got != wantClock {
					t.Errorf("StepClock(at, %v) = %q, want %q", d, got, wantClock)
				}
			}

			wantSub := wantClock + " · " + c.Detail.UnderSecond
			for _, d := range []time.Duration{time.Nanosecond, time.Millisecond, 420 * time.Millisecond, 999 * time.Millisecond} {
				if got := StepClock(c, at, d); got != wantSub {
					t.Errorf("StepClock(at, %v) = %q, want %q", d, got, wantSub)
				}
			}

			for _, tc := range []struct {
				took time.Duration
				sec  int
			}{
				{time.Second, 1},
				{1500 * time.Millisecond, 1},
				{12 * time.Second, 12},
				{59 * time.Second, 59},
				{time.Minute, 60},
				{75 * time.Second, 75},
				{125*time.Second + 800*time.Millisecond, 125},
			} {
				want := wantClock + " · " + c.Footer.Elapsed(tc.sec)
				if got := StepClock(c, at, tc.took); got != want {
					t.Errorf("StepClock(at, %v) = %q, want %q", tc.took, got, want)
				}
			}
		})
	}

	if got := StepClock(Copy{}, at, 200*time.Millisecond); got != wantClock {
		t.Errorf("StepClock(empty Copy, 200ms) = %q, want %q", got, wantClock)
	}
}
