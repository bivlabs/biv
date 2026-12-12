package parts

import (
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestStageStripFoldsToTheStageUnderWay(t *testing.T) {
	wide := Frame{Layout: Measure(80, 24), Copy: Words("ko"), Spin: 3}
	wide.Theme.Motion = true
	got := ansi.Strip(wide.StageStrip("build", nil, "2분 15초"))
	if !strings.HasPrefix(got, "  ✓ 이해 › ✓ 찾아보기 › ✓ 계획 › [⠸ 만들기] › ○ 확인 › ○ 결과 ") || !strings.HasSuffix(got, " 2분 15초") || ansi.StringWidth(got) != 80 {
		t.Errorf("wide strip: %q", got)
	}
	narrow := Frame{Layout: Measure(44, 24), Copy: Words("ko")}
	if got := ansi.Strip(narrow.StageStrip("build", nil, "2분 15초")); !strings.HasPrefix(got, "  ✓ … › [◌ 만들기 (4/6)] › ○ 확인 ") || strings.Contains(got, "결과") || ansi.StringWidth(got) != 44 {
		t.Errorf("narrow strip: %q", got)
	}
	if got := ansi.Strip(wide.StageStrip("", nil, "")); !strings.HasPrefix(got, "  [⠸ 이해] › ○ 찾아보기") {
		t.Errorf("a turn without a plan is not being understood: %q", got)
	}
	if got := ansi.Strip(wide.StageStrip("build", []string{"research"}, "")); !strings.HasPrefix(got, "  ✓ 이해 › · 찾아보기 › ✓ 계획 › [⠸ 만들기]") {
		t.Errorf("a stage nothing happened in still shows as done: %q", got)
	}
}

func TestStageStripGapHasNoBackground(t *testing.T) {
	f := Frame{Layout: Measure(80, 24), Copy: Words("ko"), Theme: theme.Resolve(colorprofile.TrueColor, true)}
	f.Full = true
	row := f.StageStrip("check", nil, "2분 15초")
	last := f.Copy.Stages[len(f.Copy.Stages)-1]
	gap := row[strings.LastIndex(row, last)+len(last) : strings.LastIndex(row, "2분")]
	if strings.Contains(gap, "48;") || strings.TrimSpace(ansi.Strip(gap)) != "" || ansi.StringWidth(row) != 80 {
		t.Errorf("the gap before the elapsed time is not bare canvas: %q", gap)
	}
}
