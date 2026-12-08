package k8s

import (
	"reflect"
	"strings"
	"testing"
)

func TestExecSpecSourceDefaultShellExplicitCommandAndValidation(t *testing.T) {
	c := Cluster{KubeconfigPath: ptr("/data/kube/01.yaml"), ContextName: "prod-eu", DefaultNamespace: ptr("shop")}
	k := NewKubectl("/usr/local/bin/kubectl", c, [][2]string{{"AWS_PROFILE", "p"}})
	spec, e := ExecSpec(k, ExecRequest{WorkspaceID: "ws", NS: "shop", Pod: "web-1", Container: ptr("web")})
	if e != nil {
		t.Fatal(e)
	}
	want := []string{"--kubeconfig", "/data/kube/01.yaml", "--context", "prod-eu", "-n", "shop", "exec", "-it", "web-1", "--container=web", "--", "sh", "-c", DefaultPodShell}
	if spec.Program != k.Program || !reflect.DeepEqual(spec.Args, want) || spec.CWD != nil || !reflect.DeepEqual(spec.Env, k.Env) {
		t.Fatal(spec)
	}
	spec, e = ExecSpec(k, ExecRequest{WorkspaceID: "ws", NS: "shop", Pod: "web-1", Command: []string{"redis-cli", "-n", "2"}})
	if e != nil {
		t.Fatal(e)
	}
	assertStep(t, spec.Args[4:], []string{"-n", "shop", "exec", "-it", "web-1", "--", "redis-cli", "-n", "2"})
	if strings.Contains(strings.Join(spec.Args, " "), "--request-timeout") {
		t.Fatal(spec)
	}
	for _, req := range []ExecRequest{{NS: "", Pod: "p"}, {NS: "shop", Pod: "--evil"}, {NS: "shop", Pod: "p", Container: ptr("--evil")}, {NS: "--server=x", Pod: "p"}} {
		if _, e := ExecSpec(k, req); e == nil {
			t.Fatal(req)
		}
	}
	spec, e = ExecSpec(k, ExecRequest{NS: " shop ", Pod: " p ", Container: ptr(" "), Command: []string{}})
	if e != nil || spec.Args[len(spec.Args)-1] != DefaultPodShell {
		t.Fatal(spec, e)
	}
}
func TestK9sSpecSourceNamespaceFallbackAndRawDefault(t *testing.T) {
	c := Cluster{KubeconfigPath: ptr("/data/kube/01.yaml"), ContextName: "prod-eu", DefaultNamespace: ptr("shop")}
	s := K9sSpec("/opt/homebrew/bin/k9s", c, nil, ptr(" kube-system "))
	assertStep(t, s.Args, []string{"--kubeconfig", "/data/kube/01.yaml", "--context", "prod-eu", "-n", "kube-system"})
	if s.Program != "/opt/homebrew/bin/k9s" || s.CWD != nil {
		t.Fatal(s)
	}
	assertStep(t, K9sSpec("k9s", c, nil, nil).Args[4:], []string{"-n", "shop"})
	c.KubeconfigPath = nil
	c.DefaultNamespace = nil
	assertStep(t, K9sSpec("k9s", c, nil, ptr(" ")).Args, []string{"--context", "prod-eu"})
	// Source does not trim/revalidate a saved default namespace at this leaf.
	c.DefaultNamespace = ptr(" saved ")
	assertStep(t, K9sSpec("k9s", c, nil, nil).Args, []string{"--context", "prod-eu", "-n", " saved "})
}
