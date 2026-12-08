package promptguard

// ScanChunk searches the old lowercase tail and the entire new raw byte chunk
// in source needle order. Only a bounded bridge and suffix are retained; no
// whole-chunk lowercase allocation or UTF-8 decoding is needed.
func ScanChunk(tail *[]byte, chunk []byte, needles []string, keep int) (string, bool) {
	longest := 0
	for _, needle := range needles {
		longest = max(longest, len(needle))
	}
	keep = max(keep, max(longest-1, 0))
	bridge := min(len(chunk), max(longest-1, 0))
	for _, b := range chunk[:bridge] {
		*tail = append(*tail, lowerASCII(b))
	}
	hit := ""
	found := false
	for _, needle := range needles {
		if containsASCII(*tail, needle, false) || containsASCII(chunk, needle, true) {
			hit, found = needle, true
			break
		}
	}
	if len(chunk) >= keep {
		*tail = (*tail)[:0]
		for _, b := range chunk[len(chunk)-keep:] {
			*tail = append(*tail, lowerASCII(b))
		}
	} else {
		for _, b := range chunk[bridge:] {
			*tail = append(*tail, lowerASCII(b))
		}
		if len(*tail) > keep {
			copy(*tail, (*tail)[len(*tail)-keep:])
			*tail = (*tail)[:keep]
		}
	}
	return hit, found
}
func lowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}
func containsASCII(hay []byte, needle string, fold bool) bool {
	if len(needle) == 0 {
		return true
	}
	if len(needle) > len(hay) {
		return false
	}
	for start := 0; start <= len(hay)-len(needle); start++ {
		match := true
		for i := range len(needle) {
			b := hay[start+i]
			if fold {
				b = lowerASCII(b)
			}
			if b != needle[i] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
func DetectApprovalInChunk(provider string, tail *[]byte, chunk []byte) []byte {
	rules := approvalsFor(provider)
	needles := []string{}
	for _, rule := range rules {
		needles = append(needles, rule.needles...)
	}
	hit, ok := ScanChunk(tail, chunk, needles, 1024)
	if !ok {
		return nil
	}
	for _, rule := range rules {
		for _, needle := range rule.needles {
			if needle == hit {
				return []byte(rule.keys)
			}
		}
	}
	return nil
}
