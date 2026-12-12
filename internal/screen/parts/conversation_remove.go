package parts

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type ConversationRemoveOutcome string

const (
	ConversationRemoved  ConversationRemoveOutcome = "removed"
	ConversationRestored ConversationRemoveOutcome = "restored"
	ConversationDeleted  ConversationRemoveOutcome = "deleted"
)

type ConversationRemoval struct {
	Outcome   ConversationRemoveOutcome
	Title     string
	RestoreBy time.Time
}

func ConversationRemoveLine(f Frame, r ConversationRemoval) string {
	c := f.Copy.ConversationRemove
	title := strings.Join(strings.Fields(oneLine(r.Title)), " ")
	untitled := title == ""
	if untitled {
		title = strings.Join(strings.Fields(oneLine(f.Copy.MovedFolder.Untitled)), " ")
		if title == "" {
			if f.Copy.Time.Korean {
				title = koMovedFolder.Untitled
			} else {
				title = enMovedFolder.Untitled
			}
		}
		if c.LowercaseUntitled {
			title = strings.ToLower(title)
		}
	}

	var (
		markStyle lipgloss.Style
		format    func(string) string
	)
	switch r.Outcome {
	case ConversationRemoved:
		markStyle = f.Theme.Info
		day := formatConversationRemoveDay(r.RestoreBy, f.Copy.Time)
		switch {
		case untitled && day != "":
			format = func(s string) string { return fmt.Sprintf(c.RemovedUntitledUntil, s, day) }
		case untitled:
			format = func(s string) string { return fmt.Sprintf(c.RemovedUntitled, s) }
		case day != "":
			format = func(s string) string { return fmt.Sprintf(c.RemovedUntil, s, day) }
		default:
			format = func(s string) string { return fmt.Sprintf(c.Removed, s) }
		}
	case ConversationRestored:
		markStyle = f.Theme.OK
		if untitled {
			format = func(s string) string { return fmt.Sprintf(c.RestoredUntitled, s) }
		} else {
			format = func(s string) string { return fmt.Sprintf(c.Restored, s) }
		}
	case ConversationDeleted:
		markStyle = f.Theme.Warn
		if untitled {
			format = func(s string) string { return fmt.Sprintf(c.DeletedUntitled, s) }
		} else {
			format = func(s string) string { return fmt.Sprintf(c.Deleted, s) }
		}
	default:
		return ""
	}

	inner := quietInnerWidth(f, "· ")
	chromeW := ansi.StringWidth(format(""))
	if titleRoom := inner - chromeW; titleRoom >= 6 && ansi.StringWidth(title) > titleRoom {
		title = briefTrim(title, titleRoom)
	}
	return quietLine(f, "· ", markStyle, format(title))
}

func formatConversationRemoveDay(at time.Time, c TimeLabels) string {
	if at.IsZero() {
		return ""
	}
	if c.Korean {
		return fmt.Sprintf("%d월 %d일", int(at.Month()), at.Day())
	}
	return at.Format("Jan 2")
}
