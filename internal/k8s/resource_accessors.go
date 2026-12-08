package k8s

// The monitor uses the same source resource JSON accessors and quantity rules
// as the console normalizers, including optional values and integer casts.
func JSONValueAt(v any, path string) (any, bool) { return valueAt(v, path) }
func JSONStringAt(v any, path string) *string    { return stringAt(v, path) }
func JSONArrayAt(v any, path string) []any       { return arrAt(v, path) }
func JSONIntAt(v any, path string) *int64        { return intAt(v, path) }
func JSONBoolAt(v any, path string) *bool {
	x, _ := valueAt(v, path)
	b, ok := x.(bool)
	if !ok {
		return nil
	}
	return &b
}
func JSONStringMap(v any) map[string]string { return stringMap(v) }
