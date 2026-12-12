package looprules

import (
	"path"
	"time"
)

type Size string

const (
	Small  Size = "small"
	Medium Size = "medium"
	Large  Size = "large"
)

type ResearchLevel string

const (
	None       ResearchLevel = "none"
	RecallOnly ResearchLevel = "recall_only"
	Quick      ResearchLevel = "quick"
	Full       ResearchLevel = "full"
)

type Inputs struct {
	Brief                       Brief
	WrittenFiles                []string
	EmptyFolder                 bool
	CanAsk                      bool
	Asked                       bool
	LessonAges                  map[string]time.Duration
	Experience                  Experience
	ExplicitTechnicalDirection  bool
	ManifestNudgeSent           bool
	ReadBudget                  int
	SourceRead                  bool
	ReadSources                 []string
	ResearchUnavailable         bool
	ConsecutiveResearchFailures int
	LookupsUsed                 int
	LookupsPending              int
}

type Waiver string

const (
	NearLimit      Waiver = "near_limit"
	NoResearchTool Waiver = "no_research_tool"
	FailedResearch Waiver = "failed_research"
	FreshLessons   Waiver = "fresh_lessons"
)

type Requirements struct {
	Size           Size
	Scale          Scale
	AllowsChanges  bool
	MinTodos       int
	NeedsPlanPage  bool
	NeedsInterview bool
	Research       ResearchLevel
	ReadCap        int
	NeedsRead      bool
	Waiver         Waiver
	NudgeManifest  bool
	NeedsStudy     bool     `json:"needs_study,omitempty"`
	StudyUnread    []string `json:"study_unread,omitempty"`
	StudyHelpers   int      `json:"study_helpers,omitempty"`
}

func Decide(in Inputs) Requirements {
	b := in.Brief
	r := Requirements{Size: Small, Scale: b.Scale, AllowsChanges: b.Kind == Change, Research: None}
	files := make(map[string]struct{}, len(in.WrittenFiles))
	for _, file := range in.WrittenFiles {
		files[file] = struct{}{}
		switch path.Base(file) {
		case "package.json", "go.mod", "requirements.txt", "pyproject.toml", "Cargo.toml", "Gemfile":
			r.NudgeManifest = !in.ManifestNudgeSent && len(b.Unfamiliar) == 0
		}
	}
	n := max(b.FilesEstimate, len(files))
	switch {
	case n >= 6 || in.EmptyFolder || len(b.Unfamiliar) > 1 || b.Risky || b.Scale == NewProduct:
		r.Size, r.MinTodos, r.NeedsPlanPage = Large, 2, true
	case n >= 3 || len(b.Unfamiliar) == 1 || len(b.DoneWhen) > 1 || b.Scale == Feature:
		r.Size, r.MinTodos = Medium, 2
	}
	r.NeedsInterview = b.Kind == Change && in.CanAsk && !in.Asked &&
		(in.EmptyFolder || len(b.OpenChoices) > 0 && r.Size != Small)
	if b.GoalID != "" {
		r.NeedsInterview = b.Kind == Change && in.CanAsk && !in.Asked && len(b.OpenChoices) != 0
	}
	switch {
	case b.Kind == Answer && len(b.Unfamiliar) == 0, r.Size == Small:
		return r
	case allFresh(b.Unfamiliar, in.LessonAges):
		r.Research = RecallOnly
		if !in.SourceRead {
			r.Waiver = FreshLessons
		}
		return r
	case r.Size == Medium || in.Experience.Level() == Experienced && in.ExplicitTechnicalDirection:
		r.Research, r.ReadCap = Quick, min(2, in.ReadBudget)
	default:
		r.Research, r.ReadCap = Full, ScaledReads(in.ReadBudget, b.Scale)
	}
	switch {
	case in.SourceRead:
	case r.ReadCap == 0:
		r.Waiver = NearLimit
	case in.ResearchUnavailable:
		r.Waiver = NoResearchTool
	case in.ConsecutiveResearchFailures >= 3:
		r.Waiver = FailedResearch
	default:
		r.NeedsRead = true
	}
	if b.Kind == Change && r.Waiver == "" && (b.Scale == Feature || b.Scale == NewProduct) {
		r.NeedsStudy = b.Study == nil
		if b.Study != nil {
			r.StudyUnread = unreadReferences(*b.Study, in.ReadSources)
		}
		if len(readAddresses(in.ReadSources)) < 2 && (in.LookupsUsed < r.ReadCap || in.LookupsPending > 0) &&
			!in.ResearchUnavailable && in.ConsecutiveResearchFailures < 3 {
			r.NeedsRead = true
		}
	}
	return r
}

func allFresh(items []string, ages map[string]time.Duration) bool {
	for _, item := range items {
		age, found := ages[item]
		if !found || age < 0 || age > 90*24*time.Hour {
			return false
		}
	}
	return len(items) > 0
}

func ResearchBudget(left float64, known bool, stopAt int) int {
	switch {
	case !known:
		return 4
	case left <= float64(stopAt)+5:
		return 0
	case left >= 50:
		return 8
	case left >= 20:
		return 4
	default:
		return 2
	}
}

func ScaledReads(admitted int, s Scale) int {
	switch {
	case admitted <= 2:
		return admitted
	case s == NewProduct:
		return admitted * 3
	case s == Feature:
		return admitted * 3 / 2
	}
	return admitted
}
