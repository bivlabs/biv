package looprules

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestSizeAndPlan(t *testing.T) {
	for _, tc := range []struct {
		name  string
		in    Inputs
		size  Size
		todos int
		page  bool
	}{
		{"zero", Inputs{}, Small, 0, false},
		{"one", Inputs{Brief: Brief{FilesEstimate: 1}}, Small, 0, false},
		{"two", Inputs{Brief: Brief{FilesEstimate: 2}}, Small, 0, false},
		{"three", Inputs{Brief: Brief{FilesEstimate: 3}}, Medium, 2, false},
		{"five", Inputs{Brief: Brief{FilesEstimate: 5}}, Medium, 2, false},
		{"six", Inputs{Brief: Brief{FilesEstimate: 6}}, Large, 2, true},
		{"distinct writes", Inputs{WrittenFiles: []string{"a", "b", "a"}}, Small, 0, false},
		{"outgrew estimate", Inputs{Brief: Brief{FilesEstimate: 1}, WrittenFiles: []string{"a", "b", "c"}}, Medium, 2, false},
		{"one outcome", Inputs{Brief: Brief{DoneWhen: []string{"one"}}}, Small, 0, false},
		{"multiple outcomes", Inputs{Brief: Brief{DoneWhen: []string{"one", "two"}}}, Medium, 2, false},
		{"one unfamiliar", Inputs{Brief: Brief{Unfamiliar: []string{"one"}}}, Medium, 2, false},
		{"two unfamiliar", Inputs{Brief: Brief{Unfamiliar: []string{"one", "two"}}}, Large, 2, true},
		{"empty folder", Inputs{EmptyFolder: true}, Large, 2, true},
		{"risky", Inputs{Brief: Brief{Risky: true}}, Large, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Decide(tc.in)
			if got.Size != tc.size || got.MinTodos != tc.todos || got.NeedsPlanPage != tc.page {
				t.Fatalf("got %+v, want %s/%d/%t", got, tc.size, tc.todos, tc.page)
			}
		})
	}
	for _, kind := range []Kind{Answer, PlanOnly, Change, ""} {
		if got := Decide(Inputs{Brief: Brief{Kind: kind}}).AllowsChanges; got != (kind == Change) {
			t.Errorf("kind %q allows changes: %v", kind, got)
		}
	}
}

func TestDeclaredScaleIsAFloor(t *testing.T) {
	for _, tc := range []struct {
		name  string
		brief Brief
		size  Size
		todos int
		page  bool
	}{
		{"new product, one file", Brief{Kind: Change, Scale: NewProduct, FilesEstimate: 1}, Large, 2, true},
		{"feature, one file", Brief{Kind: Change, Scale: Feature, FilesEstimate: 1}, Medium, 2, false},
		{"feature, six files", Brief{Kind: Change, Scale: Feature, FilesEstimate: 6}, Large, 2, true},
		{"small change, seven files", Brief{Kind: Change, Scale: SmallChange, FilesEstimate: 7}, Large, 2, true},
		{"small change, one file", Brief{Kind: Change, Scale: SmallChange, FilesEstimate: 1}, Small, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Decide(Inputs{Brief: tc.brief, ReadBudget: 8})
			if got.Size != tc.size || got.MinTodos != tc.todos || got.NeedsPlanPage != tc.page || got.Scale != tc.brief.Scale {
				t.Fatalf("got %+v, want %s/%d/%t/%s", got, tc.size, tc.todos, tc.page, tc.brief.Scale)
			}
		})
	}
	large := Decide(Inputs{Brief: Brief{Kind: Change, Risky: true}, ReadBudget: 8})
	large.Scale, large.ReadCap, large.NeedsStudy = NewProduct, 24, true
	if got := Decide(Inputs{Brief: Brief{Kind: Change, Scale: NewProduct}, ReadBudget: 8}); !reflect.DeepEqual(got, large) {
		t.Fatalf("new product %+v, large brief %+v", got, large)
	}
	for estimate := 0; estimate <= 7; estimate++ {
		in := Inputs{Brief: Brief{Kind: Change, FilesEstimate: estimate, Unfamiliar: []string{"a"}}, ReadBudget: 8}
		want := Decide(in)
		in.Brief.Scale = SmallChange
		got := Decide(in)
		got.Scale = ""
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("estimate %d: small change %+v, unstated %+v", estimate, got, want)
		}
	}
}

func TestNeedsInterview(t *testing.T) {
	for _, tc := range []struct {
		name                                string
		kind                                Kind
		files                               int
		empty, choices, canAsk, asked, want bool
	}{
		{"new project", Change, 1, true, false, true, false, true},
		{"settled", Change, 1, true, true, true, true, false},
		{"cannot ask", Change, 1, true, true, false, false, false},
		{"answer", Answer, 6, true, true, true, false, false},
		{"plan only", PlanOnly, 6, true, true, true, false, false},
		{"small choice", Change, 1, false, true, true, false, false},
		{"medium choice", Change, 3, false, true, true, false, true},
		{"large choice", Change, 6, false, true, true, false, true},
		{"medium settled request", Change, 3, false, false, true, false, false},
		{"large settled request", Change, 6, false, false, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := Brief{Kind: tc.kind, FilesEstimate: tc.files}
			if tc.choices {
				b.OpenChoices = []string{"Who uses the page?"}
			}
			got := Decide(Inputs{Brief: b, EmptyFolder: tc.empty, CanAsk: tc.canAsk, Asked: tc.asked})
			if got.NeedsInterview != tc.want {
				t.Fatalf("NeedsInterview = %t; want %t", got.NeedsInterview, tc.want)
			}
		})
	}
}

func TestSizeNeverLowersRequirements(t *testing.T) {
	var previous Requirements
	files := []string{"a", "b", "c", "d", "e", "f", "g"}
	levels := []ResearchLevel{None, RecallOnly, Quick, Full}
	for estimate := 0; estimate <= 7; estimate++ {
		previous = Requirements{}
		for i := 0; i <= len(files); i++ {
			got := Decide(Inputs{Brief: Brief{Kind: Change, FilesEstimate: estimate}, WrittenFiles: files[:i], ReadBudget: 8})
			if got.MinTodos < previous.MinTodos || previous.NeedsPlanPage && !got.NeedsPlanPage || previous.NeedsRead && !got.NeedsRead || got.ReadCap < previous.ReadCap || slices.Index(levels, got.Research) < slices.Index(levels, previous.Research) {
				t.Fatalf("estimate %d, %d writes: requirements decreased from %+v to %+v", estimate, i, previous, got)
			}
			previous = got
		}
	}
}

func TestResearchDecision(t *testing.T) {
	const cutoff = 90 * 24 * time.Hour
	for _, tc := range []struct {
		name   string
		edit   func(*Inputs)
		level  ResearchLevel
		cap    int
		need   bool
		waiver Waiver
	}{
		{"quick", func(*Inputs) {}, Quick, 2, true, ""},
		{"small change", func(in *Inputs) { in.Brief.Unfamiliar = nil }, None, 0, false, ""},
		{"local answer", func(in *Inputs) { in.Brief = Brief{Kind: Answer, FilesEstimate: 6} }, None, 0, false, ""},
		{"nonlocal answer", func(in *Inputs) { in.Brief.Kind = Answer }, Quick, 2, true, ""},
		{"large", func(in *Inputs) { in.EmptyFolder = true }, Full, 8, true, ""},
		{"quick scarce", func(in *Inputs) { in.ReadBudget = 1 }, Quick, 1, true, ""},
		{"full scarce", func(in *Inputs) { in.Brief.Risky = true; in.ReadBudget = 2 }, Full, 2, true, ""},
		{"fresh including zero age", func(in *Inputs) {
			in.Brief.Unfamiliar = []string{"a", "b"}
			in.LessonAges = map[string]time.Duration{"a": cutoff - 1, "b": 0}
		}, RecallOnly, 0, false, FreshLessons},
		{"exactly 90 days", func(in *Inputs) { in.LessonAges = map[string]time.Duration{"a": cutoff} }, RecallOnly, 0, false, FreshLessons},
		{"older than 90 days", func(in *Inputs) { in.LessonAges = map[string]time.Duration{"a": cutoff + 1} }, Quick, 2, true, ""},
		{"future", func(in *Inputs) { in.LessonAges = map[string]time.Duration{"a": -1} }, Quick, 2, true, ""},
		{"partial coverage", func(in *Inputs) {
			in.Brief.Unfamiliar = []string{"a", "b"}
			in.LessonAges = map[string]time.Duration{"a": 0}
		}, Full, 8, true, ""},
		{"empty coverage is not recall", func(in *Inputs) { in.Brief.Unfamiliar = nil; in.Brief.Risky = true }, Full, 8, true, ""},
		{"expert direction", func(in *Inputs) {
			in.EmptyFolder = true
			in.Experience.Inferred = Experienced
			in.ExplicitTechnicalDirection = true
		}, Quick, 2, true, ""},
		{"expert no direction", func(in *Inputs) { in.EmptyFolder = true; in.Experience.Inferred = Experienced }, Full, 8, true, ""},
		{"some with direction", func(in *Inputs) {
			in.EmptyFolder = true
			in.Experience.Inferred = Some
			in.ExplicitTechnicalDirection = true
		}, Full, 8, true, ""},
		{"unknown with direction", func(in *Inputs) { in.EmptyFolder = true; in.ExplicitTechnicalDirection = true }, Full, 8, true, ""},
		{"zero budget", func(in *Inputs) { in.ReadBudget = 0 }, Quick, 0, false, NearLimit},
		{"no tool", func(in *Inputs) { in.ResearchUnavailable = true }, Quick, 2, false, NoResearchTool},
		{"two failures", func(in *Inputs) { in.ConsecutiveResearchFailures = 2 }, Quick, 2, true, ""},
		{"three failures", func(in *Inputs) { in.ConsecutiveResearchFailures = 3 }, Quick, 2, false, FailedResearch},
		{"successful read wins", func(in *Inputs) { in.SourceRead = true; in.ConsecutiveResearchFailures = 3 }, Quick, 2, false, ""},
		{"no needless notice", func(in *Inputs) { in.ReadBudget = 0; in.Brief.Unfamiliar = nil }, None, 0, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := Inputs{Brief: Brief{Kind: Change, Unfamiliar: []string{"a"}}, ReadBudget: 8}
			tc.edit(&in)
			got := Decide(in)
			if got.Research != tc.level || got.ReadCap != tc.cap || got.NeedsRead != tc.need || got.Waiver != tc.waiver {
				t.Fatalf("got %+v, want %s/%d/%t/%q", got, tc.level, tc.cap, tc.need, tc.waiver)
			}
		})
	}
}

var scaledReads = map[int][4]int{8: {8, 8, 12, 24}, 4: {4, 4, 6, 12}, 2: {2, 2, 2, 2}, 0: {0, 0, 0, 0}}

var allScales = []Scale{"", SmallChange, Feature, NewProduct}

func TestScaledReads(t *testing.T) {
	for admitted, want := range scaledReads {
		for i, scale := range allScales {
			if got := ScaledReads(admitted, scale); got != want[i] {
				t.Errorf("admitted %d, scale %q: %d reads, want %d", admitted, scale, got, want[i])
			}
		}
	}
}

func TestStudyReadCapFollowsScale(t *testing.T) {
	for admitted, want := range scaledReads {
		for i, scale := range allScales {
			waiver := Waiver("")
			if admitted == 0 {
				waiver = NearLimit
			}
			full := Decide(Inputs{Brief: Brief{Kind: Change, Scale: scale, Unfamiliar: []string{"a", "b"}}, ReadBudget: admitted})
			if full.Research != Full || full.ReadCap != want[i] || full.NeedsRead != (admitted > 0) || full.Waiver != waiver {
				t.Errorf("full, admitted %d, scale %q: got %+v, want cap %d", admitted, scale, full, want[i])
			}
			if scale == NewProduct {
				continue
			}
			quick := Decide(Inputs{Brief: Brief{Kind: Change, Scale: scale, Unfamiliar: []string{"a"}}, ReadBudget: admitted})
			if quick.Research != Quick || quick.ReadCap != min(2, admitted) || quick.Waiver != waiver {
				t.Errorf("quick, admitted %d, scale %q: got %+v", admitted, scale, quick)
			}
		}
	}
}

func TestManifestNudge(t *testing.T) {
	for _, tc := range []struct {
		file                   string
		sent, unfamiliar, want bool
	}{
		{"sub/package.json", false, false, true}, {"go.mod", false, false, true}, {"requirements.txt", false, false, true}, {"pyproject.toml", false, false, true}, {"Cargo.toml", false, false, true}, {"Gemfile", false, false, true},
		{"Gemfile.lock", false, false, false}, {"pkg/go.mod", true, false, false}, {"pkg/go.mod", false, true, false},
	} {
		in := Inputs{WrittenFiles: []string{tc.file, "other"}, ManifestNudgeSent: tc.sent}
		if tc.unfamiliar {
			in.Brief.Unfamiliar = []string{"a"}
		}
		if got := Decide(in).NudgeManifest; got != tc.want {
			t.Errorf("file %q, sent %v, unfamiliar %v: nudge %v", tc.file, tc.sent, tc.unfamiliar, got)
		}
	}
}
