package site

import "strings"

func trim(s string) string              { return strings.TrimSpace(s) }
func hasPrefix(s, p string) bool        { return strings.HasPrefix(s, p) }
func propText(p Props, k string) string { v, _ := p.Get(k); s, _ := v.(string); return s }
