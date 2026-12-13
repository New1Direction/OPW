package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"unicode/utf8"
)

var errJSON = errors.New("invalid, ambiguous or unsupported JSON")

// Reject duplicate keys at every depth before unmarshaling signed data.
func checkValue(d *json.Decoder, depth int) error {
	if depth > 16 {
		return errJSON
	}
	tok, err := d.Token()
	if err != nil {
		return errJSON
	}
	switch tok {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			k, ok := key.(string)
			if err != nil || !ok || seen[k] || checkValue(d, depth+1) != nil {
				return errJSON
			}
			seen[k] = true
		}
	case json.Delim('['):
		for d.More() {
			if checkValue(d, depth+1) != nil {
				return errJSON
			}
		}
	default:
		return nil
	}
	_, err = d.Token()
	return err
}

func decode(data []byte, dst any) error {
	if !utf8.Valid(data) {
		return errJSON
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if checkValue(d, 0) != nil {
		return errJSON
	}
	if _, err := d.Token(); err != io.EOF {
		return errJSON
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil {
		return errJSON
	}
	// Typed inputs require the exact field names and types. In particular
	// reject case aliases, missing required fields and JSON nulls.
	b, err := json.Marshal(dst)
	if err != nil {
		return errJSON
	}
	var in, out any
	for _, item := range []struct {
		b   []byte
		ptr *any
	}{{data, &in}, {b, &out}} {
		d = json.NewDecoder(bytes.NewReader(item.b))
		d.UseNumber()
		if d.Decode(item.ptr) != nil {
			return errJSON
		}
	}
	if !reflect.DeepEqual(in, out) {
		return errJSON
	}
	return nil
}
