package memory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"otto/internal/serdejson"
	"reflect"
	"strconv"
	"strings"
)

// Remote response DTOs follow the source derived Serde structs, including
// positional sequences, duplicate known-field rejection, IgnoredAny unknown
// fields and f64-to-f32 narrowing. Validation uses the shared typed parser,
// rather than a permissive Go JSON struct decoder or a Value preparse.
var remoteScopeType = reflect.TypeOf(Scope(""))

func remoteField(t reflect.Type) serdejson.Field {
	f := serdejson.Field{Required: true}
	if t.Kind() == reflect.Pointer {
		f = remoteField(t.Elem())
		f.Nullable = true
		f.Required = false
		return f
	}
	if t == remoteScopeType {
		f.Kind = serdejson.Enum
		f.Variants = []string{"workspace", "story", "entity"}
		return f
	}
	switch t.Kind() {
	case reflect.String:
		f.Kind = serdejson.String
	case reflect.Bool:
		f.Kind = serdejson.Bool
	case reflect.Int64:
		f.Kind = serdejson.Int64
	case reflect.Uint64:
		f.Kind = serdejson.Uint64
	case reflect.Float32:
		f.Kind = serdejson.Float64
	case reflect.Slice:
		f.Kind = serdejson.Array
		e := remoteField(t.Elem())
		f.Element = &e
	case reflect.Struct:
		f.Kind = serdejson.Struct
		s := remoteSchema(t)
		f.Schema = &s
	default:
		panic("unsupported remote response type " + t.String())
	}
	return f
}
func remoteSchema(t reflect.Type) serdejson.Schema {
	s := serdejson.Schema{Name: t.Name()}
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		name := strings.Split(sf.Tag.Get("json"), ",")[0]
		if name == "-" {
			if t == reflect.TypeOf(Memory{}) && sf.Name == "UndoToken" {
				name = "undo_token"
			} else {
				continue
			}
		}
		f := remoteField(sf.Type)
		f.Name = name
		if t == reflect.TypeOf(MemoryHit{}) && (name == "why" || name == "reasons") {
			f.Default = true
			f.Required = false
		}
		if t == reflect.TypeOf(MemoryRef{}) && (name == "url" || name == "label") {
			f.Default = true
		}
		if name == "undo_token" {
			f.Default = true
		}
		s.Fields = append(s.Fields, f)
	}
	return s
}
func decodeRemote(raw []byte, out any) error {
	v := reflect.ValueOf(out)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return fmt.Errorf("remote destination is not a pointer")
	}
	f := remoteField(v.Elem().Type())
	if _, e := serdejson.ParseField(raw, f); e != nil {
		return e
	}
	return assignMemoryValue(raw, v.Elem(), remoteSchema)
}
func assignRemote(raw []byte, v reflect.Value) error { return assignMemoryValue(raw, v, remoteSchema) }
func assignMemoryValue(raw []byte, v reflect.Value, schemaFor func(reflect.Type) serdejson.Schema) error {
	if v.Kind() == reflect.Pointer {
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return nil
		}
		v.Set(reflect.New(v.Type().Elem()))
		return assignMemoryValue(raw, v.Elem(), schemaFor)
	}
	if v.Type() == reflect.TypeOf(SearchMode("")) {
		name, e := serdejson.ParseEnum(raw, []string{"hybrid", "semantic", "keyword"})
		if e != nil {
			return e
		}
		v.SetString(name)
		return nil
	}
	if v.Type() == remoteScopeType {
		s, e := serdejson.ParseEnum(raw, []string{"workspace", "story", "entity"})
		if e != nil {
			return e
		}
		v.SetString(s)
		return nil
	}
	switch v.Kind() {
	case reflect.Struct:
		fields, e := serdejson.Parse(raw, schemaFor(v.Type()))
		if e != nil {
			return e
		}
		for i := 0; i < v.NumField(); i++ {
			sf := v.Type().Field(i)
			name := strings.Split(sf.Tag.Get("json"), ",")[0]
			if name == "-" {
				if sf.Name != "UndoToken" {
					continue
				}
				name = "undo_token"
			}
			b, ok := fields[name]
			if !ok {
				if v.Field(i).Kind() == reflect.Slice {
					v.Field(i).Set(reflect.MakeSlice(v.Field(i).Type(), 0, 0))
				}
				continue
			}
			if err := assignMemoryValue(b, v.Field(i), schemaFor); err != nil {
				return err
			}
		}
		return nil
	case reflect.Slice:
		var rows []json.RawMessage
		if e := json.Unmarshal(raw, &rows); e != nil {
			return e
		}
		v.Set(reflect.MakeSlice(v.Type(), len(rows), len(rows)))
		for i, b := range rows {
			if e := assignMemoryValue(b, v.Index(i), schemaFor); e != nil {
				return e
			}
		}
		return nil
	case reflect.Float32:
		n, e := serdejson.NormalizeNumber(string(raw))
		if e != nil {
			return e
		}
		f, e := strconv.ParseFloat(string(n), 64)
		if e != nil {
			return e
		}
		v.SetFloat(float64(float32(f)))
		return nil
	default:
		return json.Unmarshal(raw, v.Addr().Interface())
	}
}
