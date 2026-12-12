package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

func CheckArgumentNames[T any](data []byte, target *T) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := checkNames(d, reflect.TypeOf(target).Elem()); err != nil && json.Valid(data) {
		return err
	}
	return nil
}

func checkNames(d *json.Decoder, t reflect.Type) error {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	token, err := d.Token()
	delim, container := token.(json.Delim)
	if err != nil || !container {
		return err
	}
	var fields []reflect.StructField
	if delim == '{' && t.Kind() == reflect.Struct {
		fields = reflect.VisibleFields(t)
	}
	for d.More() {
		var child reflect.Type
		if delim == '{' {
			key, err := d.Token()
			if err != nil {
				return err
			}
			if t.Kind() == reflect.Map {
				child = t.Elem()
			} else {
				child, err = argumentField(fields, key.(string))
				if err != nil {
					return err
				}
			}
		} else if t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
			child = t.Elem()
		}
		if child != nil {
			err = checkNames(d, child)
		} else {
			err = d.Decode(new(json.RawMessage))
		}
		if err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}

func argumentField(fields []reflect.StructField, key string) (reflect.Type, error) {
	folded := false
	for _, f := range fields {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "-" || f.Anonymous && name == "" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		if name == key {
			return f.Type, nil
		}
		folded = folded || strings.EqualFold(name, key)
	}
	if folded {
		return nil, fmt.Errorf("json: unknown field %q", key)
	}
	return nil, nil
}
