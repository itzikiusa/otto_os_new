package connectionimport

import (
	"otto/internal/orderedjson"
	"strings"
)

func ParseDBeaver(content string) ([]ParsedConnection, []string) {
	out, warnings := []ParsedConnection{}, []string{}
	root, e := orderedjson.Decode([]byte(content))
	if e != nil {
		return out, append(warnings, "could not parse data-sources.json: "+e.Error())
	}
	conns, ok := at(root, "connections").(*orderedjson.Object)
	if !ok {
		return out, warnings
	}
	conns.Range(func(_ string, c any) bool {
		name := asString(at(c, "name"))
		if strings.TrimSpace(name) == "" {
			name = "Unnamed"
		}
		cfg := at(c, "configuration")
		url, provider, driver := asString(at(cfg, "url")), asString(at(c, "provider")), asString(at(c, "driver"))
		token := url
		if driver != "" {
			token = driver
		}
		if provider != "" {
			token = provider
		}
		kind, e := KindForEngine(token)
		if e != nil {
			out = append(out, unsupported(Dbeaver, name, e.Error()))
			return true
		}
		host, port, database := asString(at(cfg, "host")), JSONPort(at(cfg, "port")), presentString(at(cfg, "database"))
		var user *string
		if ParseJDBCURL(url) != nil {
			user = userFromJDBC(url)
		}
		ssh, tls := dbeaverSSH(cfg), dbeaverTLS(cfg)
		if host == "" {
			j := ParseJDBCURL(url)
			if j == nil {
				warnings = append(warnings, "'"+name+"' has no host — skipped")
				return true
			}
			host, port, database = j.Host, j.Port, j.DB
		}
		params := buildDBParams(kind, host, port, user, database, ssh, tls)
		out = append(out, ParsedConnection{Source: Dbeaver, Name: name, Kind: &kind, Params: params, Supported: true, NeedsPassword: true})
		return true
	})
	return out, warnings
}
func userFromJDBC(url string) *string {
	rest := strings.TrimPrefix(url, "jdbc:")
	_, after, ok := strings.Cut(rest, "://")
	if !ok {
		return nil
	}
	if i := strings.IndexAny(after, "/?"); i >= 0 {
		after = after[:i]
	}
	i := strings.LastIndexByte(after, '@')
	if i < 0 {
		return nil
	}
	user, _, _ := strings.Cut(after[:i], ":")
	if user == "" {
		return nil
	}
	return &user
}
func dbeaverSSH(cfg any) *sshTunnel {
	h := at(cfg, "handlers", "ssh_tunnel")
	if disabled, ok := at(h, "enabled").(bool); ok && !disabled {
		return nil
	}
	p, ok := get(h, "properties")
	if !ok {
		return nil
	}
	host, ok := at(p, "host").(string)
	if !ok || host == "" {
		return nil
	}
	user, exists := get(p, "userName")
	if !exists {
		user = at(p, "user")
	}
	return &sshTunnel{host: host, port: JSONPort(at(p, "port")), user: presentString(user), identity: presentString(at(p, "keyPath"))}
}
func dbeaverTLS(cfg any) bool {
	h, ok := at(cfg, "handlers").(*orderedjson.Object)
	if !ok {
		return false
	}
	enabled := false
	h.Range(func(k string, v any) bool {
		if strings.Contains(k, "ssl") {
			flag, isBool := at(v, "enabled").(bool)
			if !isBool || flag {
				enabled = true
				return false
			}
		}
		return true
	})
	return enabled
}
