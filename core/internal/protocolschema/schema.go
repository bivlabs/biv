package protocolschema

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/protocol"
	"github.com/google/jsonschema-go/jsonschema"
)

const draft = "https://json-schema.org/draft/2020-12/schema"

type node = map[string]any
type definitions map[string]node

func wireValues(f reflect.StructField) ([]json.RawMessage, error) {
	tag, ok := f.Tag.Lookup("wirevalues")
	if !ok {
		return nil, nil
	}
	var values []json.RawMessage
	if err := json.Unmarshal([]byte(tag), &values); err != nil || len(values) == 0 {
		return nil, fmt.Errorf("%s: wirevalues must be a nonempty JSON array", f.Name)
	}
	return values, nil
}

type document struct {
	Defs    definitions     `json:"$defs"`
	Schema  string          `json:"$schema"`
	Methods map[string]node `json:"x-biv-methods"`
}

func generate() (*document, error) {
	d := &document{Defs: definitions{}, Schema: draft, Methods: map[string]node{}}
	if _, err := d.Defs.field(reflect.TypeFor[protocol.Error](), false); err != nil {
		return nil, err
	}
	kinds := map[protocol.MethodKind]string{
		protocol.Request:            "request",
		protocol.EngineNotification: "engine_notification",
		protocol.ScreenNotification: "screen_notification",
	}
	for _, m := range protocol.Methods {
		kind, ok := kinds[m.Kind]
		if !ok {
			return nil, fmt.Errorf("%s: unknown method kind %d", m.Name, m.Kind)
		}
		method := node{"kind": kind, "group": m.Group, "droppable": m.Droppable}
		for k, value := range map[string]any{"params": m.Params, "result": m.Result} {
			if value != nil {
				ref, err := d.Defs.field(reflect.TypeOf(value), false)
				if err != nil {
					return nil, fmt.Errorf("%s %s: %w", m.Name, k, err)
				}
				method[k] = ref
			}
		}
		d.Methods[m.Name] = method
	}
	return d, nil
}

func (defs definitions) field(t reflect.Type, omitEmpty bool) (node, error) {
	var s node
	switch {
	case t.Kind() == reflect.Pointer:
		elem, err := defs.field(t.Elem(), false)
		if err != nil || omitEmpty {
			return elem, err
		}
		return node{"anyOf": []node{elem, {"type": "null"}}}, nil
	case t.PkgPath() != "":
		name := t.Name()
		if _, seen := defs[name]; !seen {
			defs[name] = nil
			body, err := defs.body(t)
			if err != nil {
				return nil, err
			}
			defs[name] = body
		}
		s = node{"$ref": "#/$defs/" + name}
	default:
		var err error
		s, err = defs.body(t)
		if err != nil {
			return nil, err
		}
	}
	if omitEmpty {
		switch t.Kind() {
		case reflect.String:
			s["minLength"] = 1
		case reflect.Slice:
			if t.Elem().Kind() == reflect.Uint8 {
				s["type"], s["minLength"] = "string", 1
			} else {
				s["type"], s["minItems"] = "array", 1
			}
		case reflect.Bool:
			s["const"] = true
		case reflect.Int, reflect.Int64, reflect.Uint64, reflect.Float64:
			s["not"] = node{"const": 0}
		}
	}
	return s, nil
}

func (defs definitions) body(t reflect.Type) (node, error) {
	if t == reflect.TypeFor[time.Time]() {
		return node{"type": "string", "format": "date-time"}, nil
	}
	switch t.Kind() {
	case reflect.Struct:
		obj, err := jsonschema.ForType(t, nil)
		if err != nil {
			return nil, err
		}
		props := map[string]node{}
		for _, f := range reflect.VisibleFields(t) {
			name, options, _ := strings.Cut(f.Tag.Get("json"), ",")
			if f.Anonymous {
				if _, err := defs.field(f.Type, false); err != nil {
					return nil, err
				}
				continue
			}
			if name == "" {
				name = f.Name
			}
			if _, included := obj.Properties[name]; included {
				props[name], err = defs.field(f.Type, slices.Contains(strings.Split(options, ","), "omitempty"))
				if err != nil {
					return nil, fmt.Errorf("%s.%s: %w", t, name, err)
				}
				values, err := wireValues(f)
				if err != nil {
					return nil, err
				}
				switch len(values) {
				case 0:
				case 1:
					props[name]["const"] = values[0]
				default:
					props[name]["enum"] = values
				}
			}
		}
		s := node{"type": "object", "properties": props, "additionalProperties": false}
		if len(obj.Required) > 0 {
			slices.Sort(obj.Required)
			s["required"] = obj.Required
		}
		return s, nil
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return node{"type": []string{"string", "null"}, "contentEncoding": "base64",
				"pattern": `^([A-Za-z0-9+/]{4})*([A-Za-z0-9+/][AQgw]==|[A-Za-z0-9+/]{2}[AEIMQUYcgkosw048]=)?$`}, nil
		}
		elem, err := defs.field(t.Elem(), false)
		return node{"type": []string{"array", "null"}, "items": elem}, err
	case reflect.String:
		return node{"type": "string"}, nil
	case reflect.Bool:
		return node{"type": "boolean"}, nil
	case reflect.Int, reflect.Int64:
		return node{"type": "integer", "minimum": int64(math.MinInt64), "maximum": int64(math.MaxInt64)}, nil
	case reflect.Uint64:
		return node{"type": "integer", "minimum": 0, "maximum": uint64(math.MaxUint64)}, nil
	case reflect.Float64:
		return node{"type": "number", "minimum": -math.MaxFloat64, "maximum": math.MaxFloat64}, nil
	default:
		return nil, fmt.Errorf("unsupported wire type %v", t)
	}
}

func (d *document) bytes() ([]byte, error) {
	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
