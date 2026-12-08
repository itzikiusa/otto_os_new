package transcript

// LossyUTF8 matches Rust String::from_utf8_lossy, including incomplete trailing
// sequences. Protocol adapters should still reject invalid partial records when
// their source contract requires strict UTF-8 until a newline is published.
func LossyUTF8(raw []byte) string { return lossyUTF8(raw) }
