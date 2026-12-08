package k8s

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestKubeconfigPluginsSubcommandsWrappersAndSymlinkTargets(t *testing.T) {
	for _, command := range []string{"aws", "aws-iam-authenticator", "gke-gcloud-auth-plugin", "kubelogin", "/opt/does-not-exist/bin/aws", "aws "} {
		if e := CheckExecInvocation(command, nil); e != nil {
			t.Fatal(command, e)
		}
	}
	for _, command := range []string{"/bin/sh", "sh", "bash", "python3", "./aws", "bin/aws", "../kubelogin", "curl", ""} {
		if CheckExecInvocation(command, nil) == nil {
			t.Fatal("unsafe command accepted", command)
		}
	}
	for _, tc := range []struct {
		command string
		args    []string
		valid   bool
	}{{"kubectl", []string{"oidc-login", "get-token", "--oidc-client-id=x"}, true}, {"kubectl", []string{"exec", "pod", "--", "sh"}, false}, {"tsh", []string{"kube", "credentials"}, true}, {"doctl", []string{"kubernetes", "cluster", "kubeconfig", "exec-credential"}, true}, {"aws-vault", []string{"exec", "dev", "--", "aws", "eks", "get-token"}, true}, {"aws-vault", []string{"exec", "dev", "--", "sh", "-c", "id"}, false}, {"aws-vault", []string{"exec", "dev", "--", "saml2aws", "exec", "--", "aws"}, false}, {"saml2aws", []string{"exec", "--", "kubectl", "exec", "pod"}, false}, {"gcloud", []string{"config", "config-helper", "--format=json"}, true}, {"az", []string{"account", "get-access-token"}, true}, {"az", []string{"vm", "run-command", "invoke"}, false}} {
		if e := CheckExecInvocation(tc.command, tc.args); (e == nil) != tc.valid {
			t.Fatal(tc, e)
		}
	}
	link := filepath.Join(t.TempDir(), "aws")
	if e := os.Symlink("/bin/sh", link); e != nil {
		t.Fatal(e)
	}
	if e := CheckExecInvocation(link, nil); e == nil || !strings.Contains(e.Error(), "resolves to") {
		t.Fatal(e)
	}
}
func TestKubeconfigExtraPluginsAndContextScopedValidation(t *testing.T) {
	defer SetExtraPlugins(nil)
	refused := SetExtraPlugins([]string{"corp-kube-auth", "bash", "/opt/x", " ", "python3"})
	if !reflect.DeepEqual(refused, []string{"bash", "/opt/x", "python3"}) {
		t.Fatal(refused)
	}
	if e := CheckExecInvocation("corp-kube-auth", []string{"login"}); e != nil {
		t.Fatal(e)
	}
	SetExtraPlugins(nil)
	if CheckExecInvocation("corp-kube-auth", nil) == nil {
		t.Fatal("extra permission retained")
	}
	yaml := `contexts:
  - name: good
    context: {user: ok}
  - name: bad
    context: {user: evil}
users:
  - name: ok
    user: {exec: {command: kubelogin}}
  - name: evil
    user: {exec: {command: /bin/sh}}
`
	if e := CheckKubeconfigYAML(yaml, ptr("good")); e != nil {
		t.Fatal(e)
	}
	for _, context := range []*string{nil, ptr("bad"), ptr("missing")} {
		if e := CheckKubeconfigYAML(yaml, context); e == nil {
			t.Fatal("unsafe unselected context accepted")
		}
	}
	for _, name := range []string{"DYLD_INSERT_LIBRARIES", "LD_PRELOAD", "PYTHONSTARTUP", "AWS_CONFIG_FILE", "HOME", "PATH", "CLOUDSDK_PYTHON"} {
		block := map[string]any{"command": "aws", "env": []any{map[string]any{"name": name, "value": "/synthetic"}}}
		if CheckExecBlock(block) == nil {
			t.Fatal(name)
		}
	}
	if e := CheckExecBlock(map[string]any{"command": "aws", "env": []any{map[string]any{"name": "AWS_PROFILE", "value": "synthetic"}}}); e != nil {
		t.Fatal(e)
	}
	if e := CheckExecBlock(map[string]any{"command": "aws", "env": []any{map[string]any{"name": "AWſ_CONFIG_FILE", "value": "synthetic"}}}); e != nil {
		t.Fatal("source only ASCII-upcases environment names", e)
	}
	if CheckAuthProvider(map[string]any{"name": "gcp", "config": map[string]any{"cmd-path": "/bin/sh"}}) == nil {
		t.Fatal("legacy command accepted")
	}
	if e := CheckAuthProvider(map[string]any{"name": "oidc", "config": map[string]any{"client-id": "k"}}); e != nil {
		t.Fatal(e)
	}
}
