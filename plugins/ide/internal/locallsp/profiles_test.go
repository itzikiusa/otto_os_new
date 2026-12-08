package locallsp

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBuiltinLocalProfiles(t *testing.T) {
	for _, tc := range []struct {
		lang, executable   string
		env, args, wantEnv []string
	}{
		{"typescript", "typescript-language-server", []string{"NODE_OPTIONS= --trace-warnings  "}, []string{"--stdio"}, []string{"NODE_OPTIONS=--trace-warnings --max-old-space-size=384"}},
		{"javascript", "vtsls", []string{"NODE_OPTIONS=--max-old-space-size=768"}, []string{"--stdio"}, []string{"NODE_OPTIONS=--max-old-space-size=768"}},
		{"python", "pyright-langserver", nil, []string{"--stdio"}, []string{"NODE_OPTIONS=--max-old-space-size=384"}},
		{"python", "basedpyright-langserver", []string{"NODE_OPTIONS=  "}, []string{"--stdio"}, []string{"NODE_OPTIONS=--max-old-space-size=384"}},
		{"python", "pylsp", nil, []string{}, []string{}},
		{"rust", "rust-analyzer", nil, []string{}, []string{"RA_LRU_CAP=128"}},
		{"rust", "rust-analyzer", []string{"RA_LRU_CAP="}, []string{}, []string{"RA_LRU_CAP="}},
	} {
		t.Run(tc.lang+"/"+tc.executable+strings.Join(tc.env, ""), func(t *testing.T) {
			root := t.TempDir()
			tool := writeProfileFixture(t, tc.executable)
			launch, err := PlanBuiltin(tc.lang, LocalLease{ProjectRoot: root, ModuleRoot: root, Executable: tool, Env: tc.env})
			if err != nil || !reflect.DeepEqual(launch.Env, tc.wantEnv) || !reflect.DeepEqual(launch.Args, tc.args) || launch.Executable != tool {
				t.Fatalf("launch = %#v, error = %v", launch, err)
			}
		})
	}
}

func TestBuiltinProfilesDenyArbitraryServerAndProjectEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "outside")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ lang, module, tool string }{
		{"typescript", root, "custom-lsp"}, {"python", root, "vtsls"}, {"rust", link, "rust-analyzer"}, {"svelte", root, "svelteserver"},
	} {
		if _, err := PlanBuiltin(tc.lang, LocalLease{ProjectRoot: root, ModuleRoot: tc.module, Executable: writeProfileFixture(t, tc.tool)}); err == nil {
			t.Fatalf("accepted %s with %s under %s", tc.lang, tc.tool, tc.module)
		}
	}
}

func writeProfileFixture(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBuiltinJavaUsesHostCacheAndLombok(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	tool, jar := writeProfileFixture(t, "jdtls"), writeProfileFixture(t, "lombok-1.18.48.jar")
	lease := LocalLease{ProjectRoot: root, ModuleRoot: root, Executable: tool, Env: []string{
		"JAVA_HOME=/fixture-jdk", "OTTO_IDE_JDTLS_CACHE=" + cache, "OTTO_IDE_JDTLS_LOMBOK=" + jar,
	}}
	launch, err := PlanBuiltin("java", lease)
	wantArgs := []string{
		"--jvm-arg=-Xms128m", "--jvm-arg=-Xmx768m", "--jvm-arg=-Xss512k", "--jvm-arg=-XX:TieredStopAtLevel=1",
		"--jvm-arg=-XX:MaxMetaspaceSize=224m", "--jvm-arg=-XX:ReservedCodeCacheSize=64m", "--jvm-arg=-XX:+UseG1GC",
		"--jvm-arg=-XX:+UseStringDeduplication", "--jvm-arg=-XX:G1PeriodicGCInterval=15000", "--jvm-arg=-XX:-G1PeriodicGCInvokesConcurrent",
		"--jvm-arg=-XX:MinHeapFreeRatio=10", "--jvm-arg=-XX:MaxHeapFreeRatio=25", "--jvm-arg=-Dsun.zip.disableMemoryMapping=true",
		"--jvm-arg=-javaagent:" + jar, "-data", cache,
	}
	if err != nil || !reflect.DeepEqual(launch.Env, []string{"JAVA_HOME=/fixture-jdk"}) || !reflect.DeepEqual(launch.Args, wantArgs) {
		t.Fatalf("Java launch = %#v, error = %v", launch, err)
	}
	for _, env := range [][]string{nil, {"OTTO_IDE_JDTLS_CACHE=relative"}, {"OTTO_IDE_JDTLS_CACHE=" + cache, "OTTO_IDE_JDTLS_LOMBOK=/missing.jar"}} {
		lease.Env = env
		if _, err := PlanBuiltin("java", lease); err == nil {
			t.Fatalf("accepted invalid Java cache or agent: %v", env)
		}
	}
}
