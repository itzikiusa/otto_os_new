package expr

// ValueEqual reuses the existing serde_json::Value equality visitor. Unlike
// expression ==, it preserves integer/float kinds even at the top level.
// Inputs are the JSON values produced by the shared orderedjson decoder.
func ValueEqual(left, right any) bool { return equal(left, right, false) }
