package transcript

import "strings"

// JoinPath preserves Unix Rust PathBuf::push semantics. In particular, the OS
// resolves symlink/.. components; cleaning them here can select a different file.
func JoinPath(base string, parts ...string) string {
	for _, part := range parts {
		if strings.HasPrefix(part, "/") {
			base = part
		} else if base == "" || strings.HasSuffix(base, "/") {
			base += part
		} else {
			base += "/" + part
		}
	}
	return base
}

type pathComponent struct {
	text string
	end  int
}

func pathComponents(path string) []pathComponent {
	out := []pathComponent{}
	if strings.HasPrefix(path, "/") {
		out = append(out, pathComponent{"/", 1})
	}
	for start := 0; start < len(path); {
		end := start
		for end < len(path) && path[end] != '/' {
			end++
		}
		text := path[start:end]
		if text != "" && (text != "." || (start == 0 && len(out) == 0)) {
			out = append(out, pathComponent{text, end})
		}
		start = end + 1
	}
	return out
}

// ParentPath matches Path::parent: None differs from the parent Some("") of
// a single relative component. Interior spelling survives component removal.
func ParentPath(path string) *string {
	parts := pathComponents(path)
	if len(parts) == 0 || (len(parts) == 1 && parts[0].text == "/") {
		return nil
	}
	parent := ""
	if len(parts) > 1 {
		parent = path[:parts[len(parts)-2].end]
	}
	return &parent
}

// PathEqual compares Rust Unix path components, retaining .. and leading ./.
func PathEqual(left, right string) bool {
	a, b := pathComponents(left), pathComponents(right)
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].text != b[i].text {
			return false
		}
	}
	return true
}

// PathStartsWith compares components without filesystem access or cleaning .. .
func PathStartsWith(path, prefix string) bool {
	a, b := pathComponents(path), pathComponents(prefix)
	if len(a) < len(b) {
		return false
	}
	for i := range b {
		if a[i].text != b[i].text {
			return false
		}
	}
	return true
}
