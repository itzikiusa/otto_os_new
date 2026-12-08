package sandbox

import (
	"os"
	"path/filepath"
)

func AgentCacheEnv(dir string) [][2]string {
	out := make([][2]string, 0, len(agentCachePairs)+1)
	for _, pair := range agentCachePairs {
		out = append(out, [2]string{pair[0], lossyUTF8([]byte(filepath.Join(dir, pair[1])))})
	}
	return append(out, [2]string{"MAVEN_ARGS", "-Dmaven.repo.local=" + lossyUTF8([]byte(filepath.Join(dir, "m2")))})
}

// SeedAgentCache links only existing source config/credential files. It never
// copies secret bytes, replaces a target, or modifies the source home.
func SeedAgentCache(dir, home string, env func(string) (string, bool)) {
	for _, group := range []struct {
		sub, key, def string
		files         []string
	}{
		{"cargo", "CARGO_HOME", ".cargo", []string{"config.toml", "config", "credentials.toml", "credentials", "bin"}},
		{"gradle", "GRADLE_USER_HOME", ".gradle", []string{"gradle.properties", "init.gradle", "init.gradle.kts", "init.d"}},
	} {
		source := filepath.Join(home, group.def)
		if env != nil {
			if value, ok := env(group.key); ok && filepath.IsAbs(value) {
				source = value
			}
		}
		if !filepath.IsAbs(source) {
			continue
		}
		private := filepath.Join(dir, group.sub)
		if os.MkdirAll(private, 0755) != nil {
			continue
		}
		for _, f := range group.files {
			from, to := filepath.Join(source, f), filepath.Join(private, f)
			if exists(from) {
				if _, e := os.Lstat(to); e != nil {
					_ = os.Symlink(from, to)
				}
			}
		}
	}
}
