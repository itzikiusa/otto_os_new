package httpjson

import "otto/internal/serdejson"

// Typed unsigned fields retain Serde's numeric diagnostics and reject nested
// containers at their opening token rather than after consuming their contents.
const (
	Uint8  = serdejson.Uint8
	Uint32 = serdejson.Uint32
	Uint64 = serdejson.Uint64
	Usize  = serdejson.Usize
)
