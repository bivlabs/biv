package protocol

import (
	"runtime/debug"
	"strings"
)

func ClientVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "development"
	}
	return clientBuildVersion(info)
}

func ShortBuildVersion(info *debug.BuildInfo) string {
	if v := info.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" && setting.Value != "" {
			return setting.Value[:min(12, len(setting.Value))]
		}
	}
	return "development"
}

func clientBuildVersion(info *debug.BuildInfo) string {
	version := info.Main.Version
	if version == "" || version == "(devel)" {
		version = "development"
	}
	var revision string
	var modified bool
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			modified = setting.Value == "true"
		}
	}
	if revision != "" {
		version += " " + revision
	}
	if modified {
		version += " modified"
	}
	return strings.TrimSpace(version)
}
