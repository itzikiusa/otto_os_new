package aws

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

type DiscoveredProfile struct {
	Name        string  `json:"name"`
	Region      *string `json:"region,omitempty"`
	SSOStartURL *string `json:"sso_start_url,omitempty"`
	SSOSession  *string `json:"sso_session,omitempty"`
	RoleARN     *string `json:"role_arn,omitempty"`
	Source      string  `json:"source"`
}
type DiscoverResponse struct {
	Profiles []DiscoveredProfile `json:"profiles"`
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
func ParseINI(text string) map[string]map[string]string {
	out := map[string]map[string]string{}
	section, nested := "", ""
	haveSection := false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimRightFunc(raw, func(c rune) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\v' || c == '\f' })
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			section = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			if out[section] == nil {
				out[section] = map[string]string{}
			}
			nested = ""
			haveSection = true
			continue
		}
		if !haveSection {
			continue
		}
		key, value, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key = asciiLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		indented := strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
		if indented && nested != "" {
			out[section][nested+"."+key] = value
			continue
		}
		if value == "" {
			nested = key
		} else {
			nested = ""
		}
		out[section][key] = value
	}
	return out
}
func sortedKeys(m map[string]map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
func optional(m map[string]string, key string) *string {
	if v, ok := m[key]; ok {
		return &v
	}
	return nil
}
func DiscoverFrom(config, credentials *string) []DiscoveredProfile {
	byName := map[string]DiscoveredProfile{}
	var order []string
	if config != nil {
		ini := ParseINI(*config)
		sessions := map[string]string{}
		for sec, kv := range ini {
			if strings.HasPrefix(sec, "sso-session ") {
				if u, ok := kv["sso_start_url"]; ok {
					sessions[strings.TrimSpace(strings.TrimPrefix(sec, "sso-session "))] = u
				}
			}
		}
		for _, sec := range sortedKeys(ini) {
			name := ""
			if sec == "default" {
				name = "default"
			} else if strings.HasPrefix(sec, "profile ") {
				name = strings.TrimSpace(strings.TrimPrefix(sec, "profile "))
			}
			if name == "" {
				continue
			}
			kv := ini[sec]
			p := DiscoveredProfile{Name: name, Region: optional(kv, "region"), SSOSession: optional(kv, "sso_session"), SSOStartURL: optional(kv, "sso_start_url"), RoleARN: optional(kv, "role_arn"), Source: "config"}
			if p.SSOStartURL == nil && p.SSOSession != nil {
				if v, ok := sessions[*p.SSOSession]; ok {
					p.SSOStartURL = &v
				}
			}
			if _, ok := byName[name]; !ok {
				order = append(order, name)
			}
			byName[name] = p
		}
	}
	if credentials != nil {
		ini := ParseINI(*credentials)
		for _, sec := range sortedKeys(ini) {
			name := strings.TrimSpace(sec)
			if name == "" {
				continue
			}
			if current, ok := byName[name]; ok {
				if current.Region == nil {
					current.Region = optional(ini[sec], "region")
					byName[name] = current
				}
				continue
			}
			byName[name] = DiscoveredProfile{Name: name, Region: optional(ini[sec], "region"), Source: "credentials"}
			order = append(order, name)
		}
	}
	out := make([]DiscoveredProfile, 0, len(order))
	for _, name := range order {
		out = append(out, byName[name])
	}
	return out
}
func readUTF8(path string) *string {
	data, e := os.ReadFile(path)
	if e != nil || !utf8.Valid(data) {
		return nil
	}
	s := string(data)
	return &s
}
func DiscoverFiles(config, credentials string) []DiscoveredProfile {
	return DiscoverFrom(readUTF8(config), readUTF8(credentials))
}
func DiscoveryPaths(home string, env []string) (config, credentials string) {
	if home == "" {
		home = "/"
	}
	config = filepath.Join(home, ".aws", "config")
	credentials = filepath.Join(home, ".aws", "credentials")
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || strings.TrimSpace(value) == "" {
			continue
		}
		switch key {
		case "AWS_CONFIG_FILE":
			config = value
		case "AWS_SHARED_CREDENTIALS_FILE":
			credentials = value
		}
	}
	return
}
