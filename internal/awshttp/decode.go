package awshttp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

func decode[T any](w http.ResponseWriter, r *http.Request, schema httpjson.Schema, optional bool) (T, bool) {
	var value T
	var fields map[string]json.RawMessage
	var ok bool
	if optional {
		fields, ok = httpjson.OptionalDecode(w, r, schema)
	} else {
		fields, ok = httpjson.Decode(w, r, schema)
	}
	if !ok {
		return value, false
	}
	if fields == nil {
		return value, true
	}
	b, e := json.Marshal(fields)
	if e == nil {
		e = json.Unmarshal(b, &value)
	}
	if e != nil {
		httpjson.Text(w, 422, "Failed to deserialize the JSON body: "+e.Error())
		return value, false
	}
	return value, true
}
func stringField(name string, required bool) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.String, Required: required, Nullable: !required}
}

var upsertSchema = httpjson.Schema{Name: "UpsertAwsAccountReq", Fields: []httpjson.Field{stringField("name", false), {Name: "auth_mode", Kind: httpjson.Enum, Nullable: true, Variants: []string{"profile", "access_keys"}}, stringField("profile", false), stringField("region", false), stringField("access_key_id", false), stringField("secret_access_key", false), stringField("session_token", false), stringField("role_arn", false), stringField("endpoint_url", false), {Name: "environment", Kind: httpjson.Enum, Nullable: true, Variants: []string{"dev", "staging", "prod"}}, stringField("color", false)}}
var loginSchema = httpjson.Schema{Name: "LoginReq", Fields: []httpjson.Field{stringField("workspace_id", true)}}

type queryValues map[string]string

func query(w http.ResponseWriter, r *http.Request, known ...string) (queryValues, bool) {
	values := queryValues{}
	knownSet := map[string]bool{}
	for _, k := range known {
		knownSet[k] = true
	}
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		rawKey, rawValue, _ := strings.Cut(pair, "=")
		key, value := formDecode(rawKey), formDecode(rawValue)
		if !knownSet[key] {
			continue
		}
		if _, ok := values[key]; ok {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+key+"`")
			return nil, false
		}
		values[key] = value
	}
	return values, true
}
func (q queryValues) str(key string) *string {
	v, ok := q[key]
	if !ok {
		return nil
	}
	return &v
}
func (q queryValues) required(w http.ResponseWriter, key string) (string, bool) {
	v, ok := q[key]
	if !ok {
		httpjson.Text(w, 400, "Failed to deserialize query string: missing field `"+key+"`")
	}
	return v, ok
}
func (q queryValues) boolean(w http.ResponseWriter, key string) (*bool, bool) {
	v, ok := q[key]
	if !ok {
		return nil, true
	}
	if v != "true" && v != "false" {
		httpjson.Text(w, 400, "Failed to deserialize query string: "+key+": provided string was not `true` or `false`")
		return nil, false
	}
	b := v == "true"
	return &b, true
}
func (q queryValues) unsigned(w http.ResponseWriter, key string, bits int) (*uint64, bool) {
	v, ok := q[key]
	if !ok {
		return nil, true
	}
	if strings.HasPrefix(v, "+") {
		v = v[1:]
	}
	n, e := strconv.ParseUint(v, 10, bits)
	if e != nil {
		message := "invalid digit found in string"
		if v == "" {
			message = "cannot parse integer from empty string"
		} else if errors.Is(e, strconv.ErrRange) {
			message = "number too large to fit in target type"
		}
		httpjson.Text(w, 400, "Failed to deserialize query string: "+key+": "+message)
		return nil, false
	}
	return &n, true
}
func (q queryValues) u32(w http.ResponseWriter, key string) (*uint32, bool) {
	v, ok := q.unsigned(w, key, 32)
	if !ok || v == nil {
		return nil, ok
	}
	n := uint32(*v)
	return &n, true
}
func (q queryValues) i64(w http.ResponseWriter, key string) (*int64, bool) {
	raw, ok := q[key]
	if !ok {
		return nil, true
	}
	n, e := strconv.ParseInt(raw, 10, 64)
	if e != nil {
		detail := "invalid digit found in string"
		if raw == "" {
			detail = "cannot parse integer from empty string"
		} else if errors.Is(e, strconv.ErrRange) {
			detail = "number too large to fit in target type"
			if strings.HasPrefix(raw, "-") {
				detail = "number too small to fit in target type"
			}
		}
		httpjson.Text(w, 400, "Failed to deserialize query string: "+key+": "+detail)
		return nil, false
	}
	return &n, true
}
func unsignedField(name string, bits int) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.Value, Nullable: true, Validate: func(raw json.RawMessage) error {
		return serdejson.ValidateUnsigned(raw, bits, fmt.Sprintf("u%d", bits))
	}}
}

var presignSchema = httpjson.Schema{Name: "PresignReq", Fields: []httpjson.Field{stringField("key", true), unsignedField("expires_in", 64)}}
var downloadToSchema = httpjson.Schema{Name: "DownloadToReq", Fields: []httpjson.Field{stringField("key", true), stringField("local_dir", true), stringField("region", false)}}
