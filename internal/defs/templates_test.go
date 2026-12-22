package defs

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// The templates are where a def's author looks fields up, so each field of a
// def is in one of them, and each of them holds only fields a def can have.
func TestTemplatesShowEveryField(t *testing.T) {
	all := ""
	for _, c := range []struct {
		file string
		into any
	}{
		{"tracker.template.jsonc", &TrackerDef{}},
		{"type.template.jsonc", &TypeDef{}},
	} {
		raw, err := os.ReadFile("../../defs/templates/" + c.file)
		if err != nil {
			t.Fatal(err)
		}
		all += string(raw)
		dec := json.NewDecoder(bytes.NewReader(withoutComments(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(c.into); err != nil {
			t.Errorf("%s, comments removed: %v", c.file, err)
		}
	}
	fields, seen := map[string]bool{}, map[reflect.Type]bool{}
	jsonFields(reflect.TypeOf(TrackerDef{}), fields, seen)
	jsonFields(reflect.TypeOf(TypeDef{}), fields, seen)
	for name := range fields {
		if !strings.Contains(all, `"`+name+`"`) {
			t.Errorf("neither template mentions %q", name)
		}
	}
	if !fields["ratio_from_bytes"] || !fields["min_seed_days"] || !fields["min_uploaded"] {
		t.Error("the walk over the def's fields missed some")
	}
}

// jsonFields adds the JSON names of a struct's fields, nested ones too.
func jsonFields(typ reflect.Type, into map[string]bool, seen map[reflect.Type]bool) {
	for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct || seen[typ] {
		return
	}
	seen[typ] = true
	for _, f := range reflect.VisibleFields(typ) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "-" {
			continue
		}
		if name != "" {
			into[name] = true
		}
		jsonFields(f.Type, into, seen)
	}
}

// withoutComments drops // comments, leaving the ones inside strings.
func withoutComments(b []byte) []byte {
	var out []byte
	inString := false
	for i := 0; i < len(b); i++ {
		switch {
		case inString && b[i] == '\\':
			out = append(out, b[i])
			i++
		case b[i] == '"':
			inString = !inString
		case !inString && bytes.HasPrefix(b[i:], []byte("//")):
			for i < len(b) && b[i] != '\n' {
				i++
			}
		}
		if i < len(b) {
			out = append(out, b[i])
		}
	}
	return out
}
