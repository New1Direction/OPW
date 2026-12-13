package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"unicode/utf8"
)

// For trust documents and archived receipts, disallow duplicate names, case
// aliases and null, which encoding/json alone can silently merge or ignore.
// Only tagged struct fields, slices of them and scalar leaves are accepted.
var jsonFields sync.Map

func checkShape(d *json.Decoder, t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	value, err := d.Token()
	if err != nil || value == nil {
		return false
	}
	switch t.Kind() {
	case reflect.Slice:
		if value != json.Delim('[') {
			return false
		}
		for d.More() {
			if !checkShape(d, t.Elem()) {
				return false
			}
		}
		end, err := d.Token()
		return err == nil && end == json.Delim(']')
	case reflect.Struct:
		if value != json.Delim('{') {
			return false
		}
		props, ok := jsonFields.Load(t)
		if !ok {
			fields := map[string]reflect.Type{}
			for i := range t.NumField() {
				f := t.Field(i)
				key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				if f.IsExported() && key != "" && key != "-" {
					fields[key] = f.Type
				}
			}
			props, _ = jsonFields.LoadOrStore(t, fields)
		}
		fields := props.(map[string]reflect.Type)
		seen := make(map[string]bool, len(fields))
		for d.More() {
			k, err := d.Token()
			key, ok := k.(string)
			if err != nil || !ok || seen[key] || fields[key] == nil || !checkShape(d, fields[key]) {
				return false
			}
			seen[key] = true
		}
		end, err := d.Token()
		return err == nil && end == json.Delim('}')
	default:
		_, container := value.(json.Delim)
		return !container
	}
}
func decodeStrict(b []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if !utf8.Valid(b) || !checkShape(d, reflect.TypeOf(dst)) || d.Decode(new(any)) != io.EOF {
		return errors.New("invalid or ambiguous trust document")
	}
	return json.Unmarshal(b, dst)
}
