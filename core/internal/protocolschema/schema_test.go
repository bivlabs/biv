package protocolschema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

const (
	schemaFile = "../../protocol/schema/biv-1.schema.json"
	rewrite    = "BIV_PROTOCOL_SCHEMA_UPDATE=1 GOWORK=off go test -count=1 -run '^TestSchema$' ./internal/protocolschema/"
)

func TestSchema(t *testing.T) {
	d, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	next, err := d.bytes()
	if err != nil {
		t.Fatal(err)
	}
	update := os.Getenv("BIV_PROTOCOL_SCHEMA_UPDATE") == "1"
	old, err := os.ReadFile(schemaFile)
	if err != nil && !(os.IsNotExist(err) && update) {
		t.Fatalf("%v; from core/ run: %s", err, rewrite)
	}
	compatible := true
	if err == nil {
		compatible = t.Run("compatibility", func(t *testing.T) {
			if err := checkCompatibility(old, next); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("drift", func(t *testing.T) {
		if bytes.Equal(old, next) {
			return
		}
		if !update {
			t.Fatalf("biv-1.schema.json differs; from core/ run: %s", rewrite)
		}
		if !compatible {
			t.Fatal("refusing to overwrite an incompatible biv/1 baseline")
		}
		if err := os.MkdirAll(filepath.Dir(schemaFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(schemaFile, next, 0o644); err != nil {
			t.Fatal(err)
		}
	})
}

func checkCompatibility(old, next []byte) error {
	var before, after document
	for _, input := range []struct {
		data []byte
		doc  *document
	}{{old, &before}, {next, &after}} {
		dec := json.NewDecoder(bytes.NewReader(input.data))
		dec.UseNumber()
		if err := dec.Decode(input.doc); err != nil {
			return err
		}
		if input.doc.Schema != draft || input.doc.Defs == nil || input.doc.Methods == nil {
			return fmt.Errorf("invalid biv/1 schema document")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(before.Defs)) {
		a, b := before.Defs[name], after.Defs[name]
		if b == nil {
			return fmt.Errorf("%s: removing a definition needs biv/2", name)
		}
		ap, _ := a["properties"].(map[string]any)
		bp, _ := b["properties"].(map[string]any)
		ar, _ := a["required"].([]any)
		br, _ := b["required"].([]any)
		for _, prop := range slices.Sorted(maps.Keys(ap)) {
			switch {
			case bp[prop] == nil:
				return fmt.Errorf("%s.%s: property removal needs biv/2", name, prop)
			case !slices.Contains(ar, any(prop)) && slices.Contains(br, any(prop)):
				return fmt.Errorf("%s.%s: becoming required needs biv/2", name, prop)
			case !reflect.DeepEqual(ap[prop], bp[prop]):
				return fmt.Errorf("%s.%s: changing the property type or constraints needs biv/2", name, prop)
			}
		}
		for _, prop := range slices.Sorted(maps.Keys(bp)) {
			if _, existed := ap[prop]; !existed && slices.Contains(br, any(prop)) {
				return fmt.Errorf("%s.%s: a new required property needs biv/2", name, prop)
			}
		}
		for _, key := range []string{"properties", "required"} {
			delete(a, key)
			delete(b, key)
		}
		if !reflect.DeepEqual(a, b) {
			return fmt.Errorf("%s: changing the definition type or constraints needs biv/2", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(before.Methods)) {
		if !reflect.DeepEqual(before.Methods[name], after.Methods[name]) {
			return fmt.Errorf("%s: changing or removing a method needs biv/2", name)
		}
	}
	return nil
}

func TestCompatibilityRules(t *testing.T) {
	schema := func(properties, required, extra string) []byte {
		return fmt.Appendf(nil, `{"$schema":%q,"x-biv-methods":{},"$defs":{"Payload":{"type":"object","properties":%s,"required":%s}%s}}`, draft, properties, required, extra)
	}
	old := schema(`{"id":{"type":"string"}}`, `[]`, "")
	for _, c := range []struct {
		name string
		next []byte
		want string
	}{
		{"remove", schema(`{}`, `[]`, ""), "property removal needs biv/2"},
		{"change type", schema(`{"id":{"type":"integer"}}`, `[]`, ""), "property type or constraints needs biv/2"},
		{"require", schema(`{"id":{"type":"string"}}`, `["id"]`, ""), "becoming required needs biv/2"},
		{"extend", schema(`{"id":{"type":"string"},"text":{"$ref":"#/$defs/Text"}}`, `[]`, `,"Text":{"type":"string"}`), ""},
		{"extend required", schema(`{"id":{"type":"string"},"text":{"$ref":"#/$defs/Text"}}`, `["text"]`, `,"Text":{"type":"string"}`), "Payload.text: a new required property needs biv/2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := checkCompatibility(old, c.next)
			if c.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !bytes.Contains([]byte(err.Error()), []byte(c.want)) {
				t.Fatalf("got %v; want %q", err, c.want)
			}
		})
	}
}
