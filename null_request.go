package fiberoapi

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
)

// nullError returns an error when the JSON body, decoded into t, holds null
// where t declares a value: the body itself, a field, an item of a list or a
// value of a map. The decoder would read it as a zero value, which the client
// did not send. Free-form content (any, json.RawMessage) and keys that t does
// not declare may hold null.
func nullError(body []byte, t reflect.Type) *json.UnmarshalTypeError {
	if t == nil || !bytes.Contains(body, []byte("null")) {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil // the binding has its own say on a malformed body
	}
	return findNull(value, t, "")
}

// findNull is nullError for a decoded value. path is the dotted JSON path of
// value, as in json.UnmarshalTypeError.Field.
func findNull(value any, t reflect.Type, path string) *json.UnmarshalTypeError {
	t = dereferenceType(t)
	if t.Kind() == reflect.Interface || t == rawMessageType {
		return nil
	}
	if value == nil {
		return &json.UnmarshalTypeError{Value: "null", Type: t, Field: path}
	}
	if reflect.PointerTo(t).Implements(jsonUnmarshalerType) {
		return nil // the type has its own format
	}

	switch v := value.(type) {
	case []any:
		if t.Kind() != reflect.Slice && t.Kind() != reflect.Array {
			return nil
		}
		for _, item := range v {
			if err := findNull(item, t.Elem(), path); err != nil {
				return err
			}
		}
	case map[string]any:
		switch t.Kind() {
		case reflect.Map:
			for key, item := range v {
				if err := findNull(item, t.Elem(), joinPath(path, key)); err != nil {
					return err
				}
			}
		case reflect.Struct:
			return findNullInStruct(v, t, path)
		}
	}
	return nil
}

func findNullInStruct(object map[string]any, t reflect.Type, path string) *json.UnmarshalTypeError {
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		tag := field.Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		// The decoder reads the fields of an embedded struct from the same object.
		if field.Anonymous && name == "" && dereferenceType(field.Type).Kind() == reflect.Struct {
			if err := findNull(object, field.Type, path); err != nil {
				return err
			}
			continue
		}
		if !field.IsExported() || tag == "-" {
			continue
		}
		if name == "" {
			// Bound from the path, the query or the headers: not a body field.
			if field.Tag.Get("uri") != "" || field.Tag.Get("query") != "" || field.Tag.Get("header") != "" {
				continue
			}
			name = field.Name
		}
		for key, item := range object {
			if strings.EqualFold(key, name) { // as the decoder matches keys
				if err := findNull(item, field.Type, joinPath(path, name)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

var (
	jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()
	rawMessageType      = reflect.TypeFor[json.RawMessage]()
)

func joinPath(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}
