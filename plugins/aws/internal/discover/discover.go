// Package discover reads the account wizard's AWS profile names and metadata.
package discover

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

type profile struct {
	Name        string  `json:"name"`
	Region      *string `json:"region,omitempty"`
	SSOStartURL *string `json:"sso_start_url,omitempty"`
	SSOSession  *string `json:"sso_session,omitempty"`
	RoleARN     *string `json:"role_arn,omitempty"`
	Source      string  `json:"source"`
}

type response struct {
	Profiles []profile `json:"profiles"`
}

// Handle uses the worker's AWS profile locations, without accepting file paths
// from the request. The daemon must authorize account setup before dispatch.
func Handle(_ json.RawMessage) (any, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/"
	}
	config := readINI(awsPath(home, "AWS_CONFIG_FILE", "config"))
	credentials := readINI(awsPath(home, "AWS_SHARED_CREDENTIALS_FILE", "credentials"))
	return response{Profiles: mergeProfiles(config, credentials)}, nil
}

type sections map[string]map[string]string

func awsPath(home, override, name string) string {
	if path := os.Getenv(override); strings.TrimSpace(path) != "" {
		return path
	}
	return filepath.Join(home, ".aws", name)
}

func readINI(path string) sections {
	data, err := os.ReadFile(path)
	if err != nil || !utf8.Valid(data) {
		return nil
	}
	out := make(sections)
	var current map[string]string
	var nested bool
	for line := range strings.SplitSeq(string(data), "\n") {
		text := strings.TrimSpace(line)
		if text == "" || strings.HasPrefix(text, "#") || strings.HasPrefix(text, ";") {
			continue
		}
		if strings.HasPrefix(text, "[") && strings.HasSuffix(text, "]") {
			name := strings.TrimSpace(text[1 : len(text)-1])
			if out[name] == nil {
				out[name] = make(map[string]string)
			}
			current = out[name]
			nested = false
			continue
		}
		key, value, found := strings.Cut(text, "=")
		if current == nil || !found || (nested && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t"))) {
			continue
		}
		value = strings.TrimSpace(value)
		nested = value == ""
		switch key = strings.ToLower(strings.TrimSpace(key)); key {
		case "region", "sso_start_url", "sso_session", "role_arn":
			current[key] = value
		}
	}
	return out
}

func mergeProfiles(config, credentials sections) []profile {
	// Match the daemon's ordered section traversal: config first, then names
	// only present in credentials, sorted by raw section within each file.
	profiles := make([]profile, 0)
	positions := make(map[string]int)
	ssoURLs := make(map[string]string)
	for _, section := range sortedSections(config) {
		if name, ok := strings.CutPrefix(section, "sso-session "); ok {
			if url, found := config[section]["sso_start_url"]; found {
				ssoURLs[strings.TrimSpace(name)] = url
			}
		}
	}
	for _, section := range sortedSections(config) {
		name := "default"
		if section != "default" {
			suffix, ok := strings.CutPrefix(section, "profile ")
			name = strings.TrimSpace(suffix)
			if !ok || name == "" {
				continue
			}
		}
		fields := config[section]
		p := profile{
			Name: name, Source: "config", Region: field(fields, "region"),
			SSOStartURL: field(fields, "sso_start_url"), SSOSession: field(fields, "sso_session"), RoleARN: field(fields, "role_arn"),
		}
		if p.SSOStartURL == nil && p.SSOSession != nil {
			p.SSOStartURL = field(ssoURLs, *p.SSOSession)
		}
		if index, exists := positions[name]; exists {
			profiles[index] = p
		} else {
			positions[name] = len(profiles)
			profiles = append(profiles, p)
		}
	}
	for _, name := range sortedSections(credentials) {
		if name == "" {
			continue
		}
		region := field(credentials[name], "region")
		if index, exists := positions[name]; exists {
			if profiles[index].Region == nil {
				profiles[index].Region = region
			}
		} else {
			profiles = append(profiles, profile{Name: name, Region: region, Source: "credentials"})
		}
	}
	return profiles
}

func field(fields map[string]string, key string) *string {
	value, ok := fields[key]
	if !ok {
		return nil
	}
	return &value
}

func sortedSections(ini sections) []string {
	names := make([]string, 0, len(ini))
	for name := range ini {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
