package protocolschema

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/protocol"
)

func TestEveryMethodPayloadMatchesTheWire(t *testing.T) {
	for _, m := range protocol.Methods {
		for kind, zero := range map[string]any{"params": m.Params, "result": m.Result} {
			if zero == nil {
				continue
			}
			t.Run(m.Name+"/"+kind, func(t *testing.T) {
				full := reflect.New(reflect.TypeOf(zero)).Elem()
				populate(t, full)
				for _, value := range []any{zero, full.Interface()} {
					data, err := json.Marshal(value)
					if err != nil {
						t.Fatal(err)
					}
					if err := Validate(m.Name, kind, data); err != nil {
						t.Fatalf("%s: %v", data, err)
					}
				}
			})
		}
	}
}

func populate(t *testing.T, v reflect.Value) {
	t.Helper()
	if v.Type() == reflect.TypeFor[time.Time]() {
		v.Set(reflect.ValueOf(time.Unix(1, 123).UTC()))
		return
	}
	switch v.Kind() {
	case reflect.Struct:
		for i := range v.NumField() {
			values, err := wireValues(v.Type().Field(i))
			if err != nil {
				t.Fatal(err)
			}
			if len(values) > 0 {
				if err := json.Unmarshal(values[0], v.Field(i).Addr().Interface()); err != nil {
					t.Fatal(err)
				}
				continue
			}
			populate(t, v.Field(i))
		}
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		populate(t, v.Elem())
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		populate(t, v.Index(0))
	case reflect.String:
		v.SetString("example")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(-1)
	case reflect.Uint64, reflect.Uint8:
		v.SetUint(255)
	case reflect.Float64:
		v.SetFloat(0.25)
	default:
		t.Fatalf("no populated example for %s", v.Type())
	}
}

func TestLoopSchemaValueDomains(t *testing.T) {
	for _, c := range []struct {
		version, reads int
		valid          bool
	}{
		{1, 0, true}, {1, 2, true}, {1, 4, true}, {1, 8, true},
		{0, 0, false}, {2, 4, false}, {1, -1, false}, {1, 1, false}, {1, 9, false},
	} {
		data := fmt.Appendf(nil, `{"request_key":"k","thread":"t","text":"turn","loop":{"version":%d,"reads":%d}}`, c.version, c.reads)
		if err := validatePayload("turn/start params", data); (err == nil) != c.valid {
			t.Errorf("version %d, reads %d: %v; want valid=%t", c.version, c.reads, err, c.valid)
		}
	}
}

func TestFixtureWireBoundaries(t *testing.T) {
	for _, c := range []struct {
		method, kind, payload string
		valid                 bool
	}{
		{"preview/open", "params", `{"item":"i"}`, true},
		{"preview/open", "params", `{}`, false},
		{"preview/open", "params", `{"item":"i","path":"file"}`, false},
		{"preview/open", "params", `{"item":"i","url":"page"}`, false},
		{"thread/list", "result", `{"threads":null}`, true},
		{"thread/list", "result", `{"threads":[]}`, true},
		{"thread/list", "result", `{}`, false},
		{"thread/list", "result", `{"threads":[null]}`, false},
		{"request/progress", "params", `{"seq":18446744073709551615,"token":""}`, true},
		{"request/progress", "params", `{"seq":18446744073709551616,"token":""}`, false},
		{"request/progress", "params", `{"Change":{"seq":1},"token":""}`, false},
		{"session/attach", "params", `{"after":0}`, true},
		{"session/attach", "params", `{"after":null}`, false},
		{"session/attach", "params", `{"afetr":1}`, false},
		{"blob/read", "result", `{"data":"","size":0,"eof":true}`, true},
		{"blob/read", "result", `{"data":null,"size":0,"eof":false}`, true},
		{"blob/read", "result", `{"data":"//8=","size":2,"eof":true}`, true},
		{"blob/read", "result", `{"data":"//9=","size":2,"eof":true}`, false},
		{"blob/read", "result", `{"data":[1],"size":1,"eof":true}`, false},
		{"model/list", "result", `{"slots":[],"models":[{"id":"","label":"","provider":"","efforts":null}]}`, false},
		{"thread/start", "result", `{"thread":{"id":"","workspace":"","turns":0,"created_at":"invalid","updated_at":"0001-01-01T00:00:00Z"}}`, false},
		{"admin/shutdown", "params", `{} {}`, false},
		{"admin/shutdown", "other", `{}`, false},
		{"item/delta", "result", `{}`, false},
		{"unknown", "params", `{}`, false},
	} {
		if err := Validate(c.method, c.kind, []byte(c.payload)); (err == nil) != c.valid {
			t.Errorf("%s %s %s: got %v, want valid=%v", c.method, c.kind, c.payload, err, c.valid)
		}
	}
}

func TestScreenItemValueDomains(t *testing.T) {
	for _, tc := range []struct {
		field  string
		values []string
	}{
		{`"open":{"kind":%q}`, []string{"page", "image", "pdf", "text"}},
		{`"detail":{"evidence":{"lines":[{"text":"check","mark":%q}]}}`, []string{"checked", "unchecked", "failed"}},
	} {
		for _, value := range append(tc.values, "unknown") {
			field := fmt.Sprintf(tc.field, value)
			data := fmt.Appendf(nil, `{"seq":1,"item":{"id":"i","turn":"t","kind":"evidence","state":"completed","display":{"title":"result"},%s}}`, field)
			if err := Validate("item/completed", "params", data); (err == nil) != (value != "unknown") {
				t.Errorf("%s: %v", field, err)
			}
		}
	}
}

func TestQuestionAnswerInputSourceDomain(t *testing.T) {
	for _, c := range []struct {
		value string
		valid bool
	}{{`"typed"`, true}, {`"pasted"`, true}, {`"spoken"`, false}, {`""`, false}} {
		for _, payload := range []struct{ selector, prefix string }{
			{"turn/start params", `{"request_key":"k","thread":"t","text":"x"`},
			{"question/answer params", `{"request_key":"k","id":"q","revision":1,"answer":{"text":"x"}`},
		} {
			data := []byte(payload.prefix + `,"input_source":` + c.value + "}")
			if err := validatePayload(payload.selector, data); (err == nil) != c.valid {
				t.Errorf("%s %s: %v; want valid=%t", payload.selector, c.value, err, c.valid)
			}
		}
	}
}
