package looprules

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/research"
)

type Study struct {
	Cases      []StudyCase      `json:"cases"`
	Design     StudyDesign      `json:"design"`
	References []StudyReference `json:"references"`
}

type StudyCase struct {
	Name     string          `json:"name"`
	Takeaway string          `json:"takeaway"`
	Source   string          `json:"source"`
	Departs  *StudyDeparture `json:"departs,omitempty"`
}

type StudyDeparture struct {
	What string `json:"what"`
	Why  string `json:"why"`
}

type StudyDesign struct {
	Choice   string   `json:"choice"`
	Why      string   `json:"why"`
	Rejected []string `json:"rejected,omitempty"`
}

type StudyReference struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	Date  string `json:"date,omitempty"`
}

var errStudy = errors.New("invalid study")

func studyAddress(raw string) string {
	u, err := url.Parse(research.SourceURL(raw))
	if err != nil || u.Host == "" {
		return raw
	}
	u.Path, u.RawPath = strings.TrimSuffix(u.Path, "/"), strings.TrimSuffix(u.RawPath, "/")
	return u.String()
}

func unreadReferences(s Study, read []string) []string {
	seen := readAddresses(read)
	var unread []string
	for _, r := range s.References {
		if !seen[studyAddress(r.URL)] {
			unread = append(unread, r.URL)
		}
	}
	return unread
}

func readAddresses(read []string) map[string]bool {
	seen := make(map[string]bool, len(read))
	for _, address := range read {
		seen[studyAddress(address)] = true
	}
	return seen
}

func boundedText(s string, max int) bool {
	return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= max
}

func departureText(s string, max int) bool {
	return boundedText(s, max) && !strings.ContainsFunc(s, unicode.IsControl)
}

func validReferenceURL(raw string) bool {
	if utf8.RuneCountInString(raw) > 2048 || !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Host != ""
}

func CheckStudyDates(b Brief, published map[string]string) error {
	if b.Study == nil || len(published) == 0 {
		return nil
	}
	stated := make(map[string]string, len(published))
	for address, date := range published {
		stated[studyAddress(address)] = date
	}
	for _, r := range b.Study.References {
		if date, ok := stated[studyAddress(r.URL)]; ok && r.Date != date {
			return fmt.Errorf("%w: reference %q: its page states %s; give that date", errStudy, r.URL, date)
		}
	}
	return nil
}

func validStudyDate(d string) bool {
	_, err := time.Parse(time.DateOnly, d)
	return d == "" || err == nil
}

func (b Brief) validateStudy() error {
	s := b.Study
	if s == nil {
		return nil
	}
	if b.Scale != Feature && b.Scale != NewProduct {
		return fmt.Errorf("%w: only a feature or new product change or plan brief carries a study", errStudy)
	}
	least := 1
	if b.Scale == NewProduct {
		least = 3
	}
	if len(s.Cases) < least || len(s.Cases) > 6 {
		return fmt.Errorf("%w: give %d to 6 cases", errStudy, least)
	}
	if len(s.References) > 12 {
		return fmt.Errorf("%w: give at most 12 references", errStudy)
	}
	urls := make(map[string]bool, len(s.References))
	for _, r := range s.References {
		if !boundedText(r.Title, 160) || !validReferenceURL(r.URL) || urls[r.URL] || !validStudyDate(r.Date) {
			return fmt.Errorf("%w: reference %q needs a title, a distinct http or https URL and a real YYYY-MM-DD date or none", errStudy, r.URL)
		}
		urls[r.URL] = true
	}
	for _, c := range s.Cases {
		if !boundedText(c.Name, 80) || !boundedText(c.Takeaway, 240) || !urls[c.Source] {
			return fmt.Errorf("%w: case %q needs a name, a takeaway and the URL of one of the references", errStudy, c.Name)
		}
		if d := c.Departs; d != nil && (!departureText(d.What, 80) || !departureText(d.Why, 160)) {
			return fmt.Errorf("%w: case %q departs with what the work does differently (1 to 80 characters) and why (1 to 160), each on one line", errStudy, c.Name)
		}
	}
	d := s.Design
	if !boundedText(d.Choice, 240) || !boundedText(d.Why, 400) || len(d.Rejected) > 3 {
		return fmt.Errorf("%w: the design needs a choice, a reason and at most 3 rejected options", errStudy)
	}
	for _, r := range d.Rejected {
		if !boundedText(r, 160) {
			return fmt.Errorf("%w: a rejected option needs 1 to 160 characters", errStudy)
		}
	}
	return nil
}
