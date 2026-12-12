package skills

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var standardName = regexp.MustCompile(`^[\p{Ll}\p{Lo}\p{N}]+(-[\p{Ll}\p{Lo}\p{N}]+)*$`)

func inspectMetadata(text, id string) ([]Finding, []string, string) {
	findings, tools, compatibility := []Finding{}, []string{}, ""
	add := func(code, field, message string) {
		if len(findings) < 64 {
			findings = append(findings, Finding{Code: code, Field: field, Message: message})
		}
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if lines[0] != "---" {
		add("missing_frontmatter", "", "plain Markdown remains usable; Agent Skills frontmatter is absent")
		return findings, tools, compatibility
	}
	fields, closed := map[string]string{}, false
	for i := 1; i < len(lines); i++ {
		line := lines[i]
		if line == "---" {
			closed = true
			break
		}
		if i > 256 {
			add("unsupported_format", "", "frontmatter exceeds 256 lines; only bounded simple metadata is inspected")
			break
		}
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(key) != key || strings.ContainsAny(key, " \t") {
			add("unsupported_format", "", "only top-level scalar fields and folded description/compatibility blocks are supported")
			continue
		}
		if _, exists := fields[key]; exists {
			add("invalid_field", key, "duplicate metadata field")
			continue
		}
		value = strings.TrimSpace(value)
		switch key {
		case "name", "description", "license", "compatibility", "allowed-tools":
		case "metadata":
			add("unsupported_format", key, "arbitrary YAML metadata mappings are preserved but not interpreted")
		case "mcp", "mcpServers", "hooks", "context", "agent", "model", "disable-model-invocation", "user-invocable", "argument-hint":
			add("harness_field", key, "harness-specific metadata is preserved but has no runtime effect")
		default:
			add("unsupported_field", key, "metadata field is preserved but not interpreted")
		}
		if (key == "description" || key == "compatibility") && (value == ">" || value == "|" || value == ">-" || value == "|-") {
			pieces := []string{}
			for i+1 < len(lines) && (strings.HasPrefix(lines[i+1], " ") || strings.HasPrefix(lines[i+1], "\t")) {
				i++
				pieces = append(pieces, strings.TrimSpace(lines[i]))
			}
			value = strings.Join(pieces, " ")
		}
		if value != "" && strings.ContainsRune("[{&*!`|>", rune(value[0])) {
			add("unsupported_format", key, "complex YAML, aliases, tags, and shell preprocessing are not evaluated")
			fields[key] = ""
			continue
		}
		if strings.HasPrefix(value, "\"") || strings.HasPrefix(value, "'") {
			if len(value) < 2 || value[len(value)-1] != value[0] || strings.Contains(value, "\\") {
				add("unsupported_format", key, "only simple matching quotes without escape processing are supported")
				fields[key] = ""
				continue
			}
			value = value[1 : len(value)-1]
		}
		fields[key] = value
	}
	if !closed {
		add("unsupported_format", "", "frontmatter has no closing delimiter within the supported limit")
	}
	for _, field := range []string{"name", "description"} {
		if fields[field] == "" {
			add("missing_field", field, "Agent Skills requires a non-empty "+field)
		}
	}
	if name := fields["name"]; name != "" {
		if utf8.RuneCountInString(name) > 64 || !standardName.MatchString(name) {
			add("invalid_field", "name", "standard names use 1-64 lowercase letters, digits, and single interior hyphens")
		}
		if name != id {
			add("invalid_field", "name", "standard name differs from its directory ID; legacy selection remains usable")
		}
	}
	if utf8.RuneCountInString(fields["description"]) > 1024 {
		add("invalid_field", "description", "standard description exceeds 1024 characters")
	}
	if compatibility = fields["compatibility"]; compatibility != "" {
		add("advisory_compatibility", "compatibility", "declared environment requirements are not verified; no executable or credential probes run")
		if utf8.RuneCountInString(compatibility) > 500 {
			add("invalid_field", "compatibility", "standard compatibility exceeds 500 characters")
		}
	} else if _, exists := fields["compatibility"]; exists {
		add("invalid_field", "compatibility", "compatibility must be non-empty when declared")
	}
	if value := fields["allowed-tools"]; value != "" {
		tools = strings.Fields(value)
		add("advisory_tools", "allowed-tools", "declared tools are advisory and never confer runtime grants")
	}
	return findings, tools, compatibility
}
