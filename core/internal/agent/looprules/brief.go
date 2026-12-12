package looprules

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/agent/artifactcheck"
	"github.com/bivlabs/biv/core/internal/runstate"
	"github.com/bivlabs/biv/core/internal/tools"
)

type Kind string

const (
	Answer   Kind = "answer"
	PlanOnly Kind = "plan_only"
	Change   Kind = "change"
)

type Scale string

const (
	SmallChange Scale = "small_change"
	Feature     Scale = "feature"
	NewProduct  Scale = "new_product"
)

var scales = []Scale{"", SmallChange, Feature, NewProduct}

var errScale = errors.New("invalid scale")

type Brief struct {
	Kind          Kind                      `json:"kind"`
	Goal          string                    `json:"goal"`
	GoalID        string                    `json:"goal_id,omitempty"`
	ForWhom       string                    `json:"for_whom"`
	DoneWhen      []string                  `json:"done_when"`
	FinishIDs     []string                  `json:"finish_ids,omitempty"`
	Checks        []artifactcheck.Criterion `json:"checks,omitempty"`
	Assumptions   []string                  `json:"assumptions,omitempty"`
	Later         []string                  `json:"later,omitempty"`
	OpenChoices   []string                  `json:"open_choices,omitempty"`
	Choices       []Choice                  `json:"choice_details,omitempty"`
	FilesEstimate int                       `json:"files_estimate"`
	Scale         Scale                     `json:"scale,omitempty"`
	Unfamiliar    []string                  `json:"unfamiliar,omitempty"`
	Risky         bool                      `json:"risky,omitempty"`
	PlanPage      string                    `json:"plan_page,omitempty"`
	Learned       []Lesson                  `json:"learned,omitempty"`
	Corrected     []Correction              `json:"corrected,omitempty"`
	Study         *Study                    `json:"study,omitempty"`
	Alternatives  *Alternatives             `json:"alternatives,omitempty"`
}

type Choice struct {
	ID          string   `json:"choice_id"`
	Class       string   `json:"class"`
	Provenance  string   `json:"provenance"`
	Reason      string   `json:"reason"`
	Recommended string   `json:"recommended_option_id,omitempty"`
	Paths       []string `json:"dependent_paths,omitempty"`
	Reference   string   `json:"reference,omitempty"`
}

var decisionID = regexp.MustCompile(runstate.IDPattern)

func (b Brief) Choice(id string) (Choice, bool) {
	for _, c := range b.Choices {
		if c.ID == id {
			return c, true
		}
	}
	return Choice{}, false
}

func (b Brief) validateChoices() error {
	if b.GoalID == "" && len(b.Choices) == 0 && len(b.FinishIDs) == 0 {
		return nil
	}
	if !decisionID.MatchString(b.GoalID) || len(b.FinishIDs) != len(b.DoneWhen) {
		return errors.New("supply a goal_id and one finish_id per outcome")
	}
	seen := map[string]bool{}
	for _, id := range b.FinishIDs {
		if !decisionID.MatchString(id) || seen[id] {
			return errors.New("finish IDs must be valid and distinct")
		}
		seen[id] = true
	}
	if len(b.Choices) > 32 {
		return errors.New("at most 32 decision records")
	}
	clear(seen)
	for _, c := range b.Choices {
		if !decisionID.MatchString(c.ID) || seen[c.ID] || strings.TrimSpace(c.Reason) == "" {
			return errors.New("each decision needs a distinct ID and a reason")
		}
		seen[c.ID] = true
		personal := slices.Contains([]string{"scope", "taste", "use", "business_rule", "cost"}, c.Class)
		if !personal && c.Class != "technical" && c.Class != "fact" {
			return fmt.Errorf("unknown decision class for %q", c.ID)
		}
		if err := b.validateReference(c); err != nil {
			return err
		}
		if slices.Contains(b.OpenChoices, c.ID) {
			if !personal || c.Provenance != "unresolved" || !decisionID.MatchString(c.Recommended) {
				return fmt.Errorf("open choice %q needs a personal decision and one recommended option ID", c.ID)
			}
			if _, err := tools.NormalizeWriteScope(c.Paths); err != nil {
				return err
			}
		} else if !slices.Contains([]string{"request", "files", "memory", "technical_default"}, c.Provenance) || c.Recommended != "" || len(c.Paths) != 0 {
			return fmt.Errorf("settled decision %q needs its source, not a recommendation or dependent paths", c.ID)
		}
	}
	for _, id := range b.OpenChoices {
		if !seen[id] {
			return fmt.Errorf("open choice %q has no decision record", id)
		}
	}
	return nil
}

func (b Brief) CheckRevision(previous Brief, open, settled map[string]bool) error {
	if slices.Index(scales, b.Scale) < slices.Index(scales, previous.Scale) {
		return fmt.Errorf("retain the stated scale %q or raise it", previous.Scale)
	}
	if err := b.checkAlternativesRevision(previous); err != nil {
		return err
	}
	if previous.Study != nil && b.Study == nil {
		return fmt.Errorf("%w: retain the recorded study; revise it instead", errStudy)
	}
	for _, c := range previous.Checks {
		if !slices.Contains(b.Checks, c) {
			return fmt.Errorf("retain the promised check %q, its target and expectation", c.ID)
		}
	}
	for _, c := range b.Choices {
		if open[c.ID] && c.Provenance != "unresolved" || settled[c.ID] && c.Provenance == "unresolved" {
			return fmt.Errorf("choice %q conflicts with its recorded settlement", c.ID)
		}
	}
	for _, id := range previous.OpenChoices {
		old, ok := previous.Choice(id)
		if !ok || !open[id] {
			continue
		}
		next, ok := b.Choice(id)
		if !ok || !slices.Contains(b.OpenChoices, id) || old.Class != next.Class || old.Recommended != next.Recommended || !slices.Equal(old.Paths, next.Paths) {
			return fmt.Errorf("retain unresolved choice %q and its dependency until answered", id)
		}
	}
	return nil
}

func (b Brief) BlockingChoice(open map[string]bool, target []string) string {
	for _, id := range slices.Sorted(maps.Keys(open)) {
		c, ok := b.Choice(id)
		paths, err := tools.NormalizeWriteScope(c.Paths)
		if !ok || err != nil || len(target) == 0 || tools.WriteScopesOverlap(paths, target) {
			return id
		}
	}
	return ""
}

type Lesson struct {
	Item     string `json:"item"`
	Takeaway string `json:"takeaway"`
	Quote    string `json:"quote"`
}

type Correction struct {
	Name       string `json:"name"`
	Rule       string `json:"rule,omitempty"`
	Quote      string `json:"quote"`
	Everywhere bool   `json:"everywhere,omitempty"`
	Withdraw   bool   `json:"withdraw,omitempty"`
}

var correctionName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func (b Brief) validateCorrections() error {
	if len(b.Corrected) > 4 {
		return errors.New("at most 4 corrections")
	}
	for _, c := range b.Corrected {
		if len(c.Name) > 60 || !correctionName.MatchString(c.Name) || strings.TrimSpace(c.Quote) == "" ||
			!c.Withdraw && strings.TrimSpace(c.Rule) == "" {
			return errors.New("a correction needs a lowercase name, the user's words and a rule unless it withdraws one")
		}
	}
	return nil
}

func (b Brief) Validate() error {
	switch b.Kind {
	case Answer, PlanOnly, Change:
	default:
		return fmt.Errorf("unknown brief kind %q", b.Kind)
	}
	if b.Kind == Answer && b.Scale != "" || b.Kind != Answer && (b.Scale == "" || !slices.Contains(scales, b.Scale)) {
		return fmt.Errorf("%w: a change or plan_only brief states its scale as small_change, feature or new_product, and an answer brief states none (got %q)", errScale, b.Scale)
	}
	if strings.TrimSpace(b.Goal) == "" || strings.TrimSpace(b.ForWhom) == "" {
		return errors.New("goal and for_whom are required")
	}
	if len(b.DoneWhen) < 1 || len(b.DoneWhen) > 8 {
		return errors.New("done_when must contain 1 to 8 outcomes")
	}
	for _, outcome := range b.DoneWhen {
		if strings.TrimSpace(outcome) == "" {
			return errors.New("done_when contains a blank outcome")
		}
	}
	if b.FilesEstimate < 0 || utf8.RuneCountInString(b.PlanPage) > 1500 {
		return errors.New("files_estimate must be nonnegative and plan_page at most 1500 characters")
	}
	if len(b.OpenChoices) > 8 || len(b.Later) > 8 || slices.ContainsFunc(b.Later, func(s string) bool { return strings.TrimSpace(s) == "" }) {
		return errors.New("open_choices and later may each contain at most 8 items, and later no blank one")
	}
	choices := make(map[string]bool, len(b.OpenChoices))
	for _, choice := range b.OpenChoices {
		if choice == "" || strings.TrimSpace(choice) != choice || choices[choice] {
			return errors.New("open_choices must be distinct, nonblank, trimmed choices")
		}
		choices[choice] = true
	}
	seen := make(map[string]bool, len(b.Unfamiliar))
	for _, item := range b.Unfamiliar {
		if item == "" || strings.TrimSpace(item) != item || seen[item] {
			return errors.New("unfamiliar items must be distinct, nonblank, trimmed names")
		}
		seen[item] = true
	}
	for _, lesson := range b.Learned {
		if !seen[lesson.Item] || strings.TrimSpace(lesson.Takeaway) == "" || strings.TrimSpace(lesson.Quote) == "" {
			return errors.New("a lesson needs an unfamiliar item, takeaway and source quote")
		}
	}
	if err := b.validateChoices(); err != nil {
		return err
	}
	if err := b.validateCorrections(); err != nil {
		return err
	}
	if err := b.validateStudy(); err != nil {
		return err
	}
	if err := b.validateAlternatives(); err != nil {
		return err
	}
	checked := map[string]bool{}
	for _, c := range b.Checks {
		if b.Kind != Change || checked[c.ID] || !slices.Contains(b.FinishIDs, c.ID) || !c.Valid() {
			return fmt.Errorf("invalid or unbound artifact check %q", c.ID)
		}
		checked[c.ID] = true
	}
	return nil
}

type TodoStatus string

const (
	Pending TodoStatus = "pending"
	Doing   TodoStatus = "doing"
	Done    TodoStatus = "done"
	Dropped TodoStatus = "dropped"
)

type Todo struct {
	ID     string     `json:"id"`
	Title  string     `json:"title"`
	Status TodoStatus `json:"status"`
}

func ValidateTodos(list []Todo) error {
	if len(list) > 64 {
		return errors.New("a todo list may contain at most 64 items")
	}
	ids := make(map[string]bool, len(list))
	doing := false
	for _, item := range list {
		if strings.TrimSpace(item.ID) == "" || ids[item.ID] {
			return errors.New("todo IDs must be nonblank and unique")
		}
		ids[item.ID] = true
		if strings.TrimSpace(item.Title) == "" || len(item.Title) > 256 {
			return errors.New("todo titles must be nonblank and at most 256 bytes")
		}
		switch item.Status {
		case Doing:
			if doing {
				return errors.New("only one todo may be doing")
			}
			doing = true
		case Pending, Done, Dropped:
		default:
			return fmt.Errorf("unknown todo status %q", item.Status)
		}
	}
	return nil
}
