package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
)

type object = map[string]json.RawMessage

type ToolInput struct {
	Name    string
	Input   json.RawMessage
	tool    string
	native  bool
	observe json.RawMessage
	marker  json.RawMessage
}

var sharedNames = map[string]string{
	"run_command": "Bash", "read_file": "Read", "write_file": "Write", "edit_file": "Edit",
}

func decodeObject(raw json.RawMessage) (object, error) {
	if !json.Valid(raw) {
		return nil, errors.New("invalid tool input JSON")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, _ := d.Token(); t != json.Delim('{') {
		return nil, errors.New("tool input must be an object")
	}
	o := make(object)
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		k := t.(string)
		if _, ok := o[k]; ok {
			return nil, fmt.Errorf("duplicate tool field %q", k)
		}
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return nil, err
		}
		o[k] = v
	}
	return o, nil
}

func MapTool(name string, raw json.RawMessage) (ToolInput, error) {
	m := ToolInput{Name: name, tool: name}
	o, err := decodeObject(raw)
	if err != nil {
		return m, err
	}
	if strings.HasPrefix(name, "mcp__") {
		m.Input = raw
		return m, nil
	}
	if shared, ok := sharedNames[name]; ok {
		m.Name = shared
	}
	if name == "run_command" {
		m.observe = o["observe"]
		delete(o, "observe")
	}
	view, err := translate(name, o, false)
	if err != nil {
		m.marker = o["biv_native"]
		m.native = true
		view = o
		view["biv_native"] = json.RawMessage("true")
	}
	m.Input, err = json.Marshal(view)
	return m, err
}

func (m ToolInput) Restore(raw json.RawMessage) (string, json.RawMessage, error) {
	o, err := decodeObject(raw)
	if err != nil {
		return "", nil, err
	}
	switch {
	case strings.HasPrefix(m.tool, "mcp__"):
		return m.tool, raw, nil
	case m.native:
		delete(o, "biv_native")
		if m.marker != nil {
			o["biv_native"] = m.marker
		}
	default:
		o, err = translate(m.tool, o, true)
		if err != nil {
			return "", nil, err
		}
	}
	if m.tool == "run_command" {
		for k := range o {
			if strings.EqualFold(k, "observe") {
				return "", nil, errors.New("a hook cannot replace the command observation")
			}
		}
		if m.observe != nil {
			o["observe"] = m.observe
		}
	}
	data, err := json.Marshal(o)
	return m.tool, data, err
}

func text(v json.RawMessage) (string, error) {
	var s *string
	if err := json.Unmarshal(v, &s); err != nil || s == nil {
		return "", errors.New("expected a string")
	}
	return *s, nil
}

func translate(tool string, src object, reverse bool) (object, error) {
	o := maps.Clone(src)
	result := make(object)
	rename := func(a, b string) error {
		if reverse {
			a, b = b, a
		}
		if _, err := text(o[a]); err != nil {
			return fmt.Errorf("%s: %w", a, err)
		}
		result[b] = o[a]
		delete(o, a)
		return nil
	}
	switch tool {
	case "run_command":
		var err error
		if reverse {
			s, e := text(o["command"])
			if e != nil {
				return nil, e
			}
			argv, e := splitCommand(s)
			if e != nil {
				return nil, e
			}
			result["argv"], err = json.Marshal(argv)
			delete(o, "command")
		} else {
			var args []json.RawMessage
			if e := json.Unmarshal(o["argv"], &args); e != nil || len(args) == 0 {
				return nil, errors.New("expected nonempty argv")
			}
			words := make([]string, len(args))
			for i, raw := range args {
				s, e := text(raw)
				if e != nil || strings.IndexByte(s, 0) >= 0 || (i == 0 && s == "") {
					return nil, errors.New("invalid argv word")
				}
				words[i] = quoteWord(s)
			}
			result["command"], err = json.Marshal(strings.Join(words, " "))
			delete(o, "argv")
		}
		if err != nil {
			return nil, err
		}
		from, to := "timeout_seconds", "timeout"
		if reverse {
			from, to = to, from
		}
		if v, ok := o[from]; ok {
			var n int64
			if json.Unmarshal(v, &n) != nil || n <= 0 || n > 86400000 {
				return nil, errors.New("invalid command timeout")
			}
			if reverse {
				if n%1000 != 0 {
					return nil, errors.New("timeout must represent whole seconds")
				}
				n /= 1000
			} else {
				if n > 86400 {
					return nil, errors.New("timeout exceeds one day")
				}
				n *= 1000
			}
			result[to], _ = json.Marshal(n)
			delete(o, from)
		}
	case "read_file", "write_file", "edit_file":
		if err := rename("path", "file_path"); err != nil {
			return nil, err
		}
		switch tool {
		case "read_file":
			if _, ok := o["pages"]; ok {
				if err := rename("pages", "pages"); err != nil {
					return nil, err
				}
			}
		case "write_file":
			if err := rename("content", "content"); err != nil {
				return nil, err
			}
		case "edit_file":
			if err := rename("old", "old_string"); err != nil {
				return nil, err
			}
			if err := rename("new", "new_string"); err != nil {
				return nil, err
			}
			if reverse && string(o["replace_all"]) == "false" {
				delete(o, "replace_all")
			}
		}
	default:
		return nil, fmt.Errorf("no shared input for %s", tool)
	}
	if len(o) != 0 {
		return nil, fmt.Errorf("unmapped fields on %s", tool)
	}
	return result, nil
}
