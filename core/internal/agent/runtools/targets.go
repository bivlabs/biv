package runtools

import (
	"strings"

	"github.com/bivlabs/biv/core/internal/research"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

type target struct{ URL, Path, Mode, Query string }

var WebReading = []string{"read_source", "search_web", "read_page"}

var RunRecords = []string{"set_brief", "set_todo", "skill_select"}

func sourceTarget(v View, t target) registry.Effects {
	if len(v.Research.Definitions) != 0 && research.ValidateURL(t.URL) == nil {
		return registry.Outbound
	}
	return 0
}

func searchTarget(v View, t target) registry.Effects {
	if v.AllowsMode("search") && strings.TrimSpace(t.Query) != "" && len(t.Query) <= 2048 {
		return registry.Outbound
	}
	return 0
}

func pageTarget(v View, t target) registry.Effects {
	if (t.Mode == "fresh" || t.Mode == "profile") && v.AllowsMode(t.Mode) && research.ValidateURL(t.URL) == nil {
		return registry.Outbound
	}
	return 0
}

func htmlTarget(v View, t target) registry.Effects {
	if v.AllowsMode("local") && t.Path != "" {
		return registry.Read
	}
	return 0
}

func openTarget(v View, t target) registry.Effects {
	if t.URL == "" {
		return htmlTarget(v, t)
	}
	if t.Path == "" && v.AllowsMode("fresh") && research.ValidateURL(t.URL) == nil {
		return registry.Outbound
	}
	return 0
}
