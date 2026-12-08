package telemetry

import "otto/internal/serdejson"

// Request schemas reuse the instrumentation DTO's exact ordered typed fields.
// Owned copies keep HTTP extraction from mutating the shared leaf contract.
func ConfigRequestSchema() serdejson.Schema {
	s := copyRequestSchema(configSchema)
	s.DenyUnknown = true
	return s
}
func SpanRequestSchema() serdejson.Schema {
	s := copyRequestSchema(spanRecordSchema)
	s.DenyUnknown = true
	return s
}
func copyRequestSchema(s serdejson.Schema) serdejson.Schema {
	out := s
	out.Fields = make([]serdejson.Field, len(s.Fields))
	for i, f := range s.Fields {
		out.Fields[i] = copyRequestField(f)
	}
	return out
}
func copyRequestField(f serdejson.Field) serdejson.Field {
	out := f
	out.Aliases = append([]string(nil), f.Aliases...)
	out.Variants = append([]string(nil), f.Variants...)
	if f.Schema != nil {
		s := copyRequestSchema(*f.Schema)
		out.Schema = &s
	}
	if f.Element != nil {
		v := copyRequestField(*f.Element)
		out.Element = &v
	}
	if f.FixedLength != nil {
		v := *f.FixedLength
		out.FixedLength = &v
	}
	return out
}
