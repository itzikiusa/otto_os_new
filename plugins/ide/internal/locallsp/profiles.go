package locallsp

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// SupportsBuiltinProfile reports the normalized languages offered by this worker.
func SupportsBuiltinProfile(language string) bool {
	switch language {
	case "go", "cpp", "typescript", "javascript", "python", "rust", "java":
		return true
	default:
		return false
	}
}

// PlanBuiltin uses only the approved resolver's fixed, local server profiles.
// Editor initialization and workspace configuration remain on the raw LSP stream.
func PlanBuiltin(language string, lease LocalLease) (LocalLaunch, error) {
	server := filepath.Base(lease.Executable)
	switch {
	case language == "go" && server == "gopls":
		launch, err := PlanGo(GoLease{ProjectRoot: lease.ProjectRoot, ModuleRoot: lease.ModuleRoot,
			Executable: lease.Executable, Env: lease.Env})
		return launch.LocalLaunch, err
	case language == "cpp" && server == "clangd":
		return PlanCpp(lease)
	case (language == "typescript" || language == "javascript") && (server == "typescript-language-server" || server == "vtsls"),
		language == "python" && (server == "pyright-langserver" || server == "basedpyright-langserver"):
		return planNodeServer(lease)
	case language == "python" && server == "pylsp":
		return planLocal(lease)
	case language == "rust" && server == "rust-analyzer":
		launch, err := planLocal(lease)
		if err == nil && !hasEnv(launch.Env, "RA_LRU_CAP") {
			launch.Env = append(launch.Env, "RA_LRU_CAP=128")
		}
		return launch, err
	case language == "java" && server == "jdtls":
		return planJava(lease)
	default:
		return LocalLaunch{}, errors.New("local editor LSP executable is unsupported for the selected language")
	}
}

func planNodeServer(lease LocalLease) (LocalLaunch, error) {
	launch, err := planLocal(lease)
	if err != nil {
		return LocalLaunch{}, err
	}
	launch.Args = []string{"--stdio"}
	const cap = "--max-old-space-size=384"
	for i, entry := range launch.Env {
		key, value, _ := strings.Cut(entry, "=")
		if key != "NODE_OPTIONS" {
			continue
		}
		if !strings.Contains(value, "--max-old-space-size") {
			launch.Env[i] = "NODE_OPTIONS=" + strings.TrimSpace(strings.TrimSpace(value)+" "+cap)
		}
		return launch, nil
	}
	launch.Env = append(launch.Env, "NODE_OPTIONS="+cap)
	return launch, nil
}

// These JVM settings match the frozen native launcher. The cache root and agent
// belong to the host's installation and never come from an LSP client.
var jdtlsJVMFlags = []string{
	"-Xms128m", "-Xmx768m", "-Xss512k", "-XX:TieredStopAtLevel=1",
	"-XX:MaxMetaspaceSize=224m", "-XX:ReservedCodeCacheSize=64m",
	"-XX:+UseG1GC", "-XX:+UseStringDeduplication", "-XX:G1PeriodicGCInterval=15000",
	"-XX:-G1PeriodicGCInvokesConcurrent", "-XX:MinHeapFreeRatio=10", "-XX:MaxHeapFreeRatio=25",
	"-Dsun.zip.disableMemoryMapping=true",
}

func planJava(lease LocalLease) (LocalLaunch, error) {
	launch, err := planLocal(lease)
	if err != nil {
		return LocalLaunch{}, err
	}
	var cache, lombok string
	env := launch.Env[:0]
	for _, entry := range launch.Env {
		key, value, _ := strings.Cut(entry, "=")
		switch key {
		case "OTTO_IDE_JDTLS_CACHE":
			cache = value
		case "OTTO_IDE_JDTLS_LOMBOK":
			lombok = value
		default:
			env = append(env, entry)
		}
	}
	launch.Env = env
	if _, err := canonicalDirectory(cache); err != nil {
		return LocalLaunch{}, errors.New("an existing host-authorized JDTLS cache directory is required")
	}
	for _, flag := range jdtlsJVMFlags {
		launch.Args = append(launch.Args, "--jvm-arg="+flag)
	}
	if lombok != "" {
		if !filepath.IsAbs(lombok) || filepath.Ext(lombok) != ".jar" {
			return LocalLaunch{}, errors.New("invalid host-authorized JDTLS agent")
		}
		if info, err := os.Stat(lombok); err != nil || !info.Mode().IsRegular() {
			return LocalLaunch{}, errors.New("the host-authorized JDTLS agent is unavailable")
		}
		launch.Args = append(launch.Args, "--jvm-arg=-javaagent:"+lombok)
	}
	launch.Args = append(launch.Args, "-data", cache)
	return launch, nil
}
