package skills

import "strings"

func metadata(text, fallback string) (string, string) {
	name, description := fallback, ""
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) < 2 || lines[0] != "---" {
		return name, description
	}
	for i := 1; i < len(lines) && lines[i] != "---"; i++ {
		key, value, ok := strings.Cut(lines[i], ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch key {
		case "name":
			if value = strings.Trim(value, `"'`); strings.TrimSpace(value) != "" {
				name = value
			}
		case "description":
			if value == ">" || value == "|" || value == ">-" || value == "|-" {
				var pieces []string
				for i+1 < len(lines) && (strings.HasPrefix(lines[i+1], " ") || strings.HasPrefix(lines[i+1], "\t")) {
					i++
					pieces = append(pieces, strings.TrimSpace(lines[i]))
				}
				value = strings.Join(pieces, " ")
			}
			description = strings.Trim(value, `"'`)
		}
	}
	return name, description
}
