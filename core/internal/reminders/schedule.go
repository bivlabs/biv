package reminders

import "time"

type schedule struct {
	first  time.Time
	loc    *time.Location
	repeat Recurrence
}

func scheduleOf(e Entry) (schedule, error) {
	loc, err := time.LoadLocation(e.Zone)
	if err != nil {
		return schedule{}, err
	}
	return schedule{first: e.First.In(loc), loc: loc, repeat: e.Recurrence}, nil
}

func (s schedule) days() int {
	if s.repeat.Repeat == Weekly {
		return 7
	}
	return 1
}

func (s schedule) at(k int) time.Time {
	switch s.repeat.Repeat {
	case Daily, Weekly:
		y, m, d := s.first.Date()
		h, mi, sec := s.first.Clock()
		return time.Date(y, m, d+k*s.days(), h, mi, sec, s.first.Nanosecond(), s.loc).UTC()
	case EveryMinutes:
		return s.first.Add(time.Duration(k) * s.interval()).UTC()
	}
	return s.first.UTC()
}

func (s schedule) interval() time.Duration {
	return time.Duration(s.repeat.Minutes) * time.Minute
}

func (s schedule) last(t time.Time) int {
	if t.Before(s.first) {
		return -1
	}
	switch s.repeat.Repeat {
	case Once:
		return 0
	case EveryMinutes:
		return int(t.Sub(s.first) / s.interval())
	}
	k := civilDays(s.first, t.In(s.loc)) / s.days()
	for k > 0 && s.at(k).After(t) {
		k--
	}
	for !s.at(k + 1).After(t) {
		k++
	}
	return k
}

func (s schedule) following(t time.Time) (time.Time, bool) {
	k := s.last(t)
	if s.repeat.Repeat == Once && k >= 0 {
		return time.Time{}, false
	}
	return s.at(k + 1), true
}

func civilDays(from, to time.Time) int {
	date := func(t time.Time) time.Time {
		y, m, d := t.Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	return int(date(to).Sub(date(from)) / (24 * time.Hour))
}
