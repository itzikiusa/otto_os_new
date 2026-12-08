package orderedjson

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// DecodeMaterialized observes a trusted projection previously emitted by
// Marshal. It reconstructs that Value's numeric kinds/bits and insertion order;
// it does not repeat serde_json's approximate input-number materialization.
// External request/DB bytes must use Decode instead. This observer is not an
// alternative source JSON acceptance policy.
func DecodeMaterialized(raw []byte) (any, error) {
	if !json.Valid(raw) {
		return nil, fmt.Errorf("invalid materialized JSON projection")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	return readWithNumber(d, func(n json.Number) (any, error) {
		s := string(n)
		if strings.ContainsAny(s, ".eE") || s == "-0" {
			return strconv.ParseFloat(s, 64)
		}
		if strings.HasPrefix(s, "-") {
			if _, e := strconv.ParseInt(s, 10, 64); e != nil {
				return nil, e
			}
		} else {
			if _, e := strconv.ParseUint(s, 10, 64); e != nil {
				return nil, e
			}
		}
		return n, nil
	})
}
