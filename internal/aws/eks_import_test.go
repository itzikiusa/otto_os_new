package aws

import (
	"context"
	"os"
	"otto/internal/k8s"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceEKSImportPrivateKubeconfigPolicyAndPersistence(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("keys"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("private")})
	if e != nil {
		t.Fatal(e)
	}
	row, e := s.Repo.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	bin, _ := s.binary()
	script := `#!/bin/sh
cat > "$6" <<YAML
apiVersion: v1
kind: Config
contexts:
- name: $8
  context: {cluster: c, user: u}
users:
- name: u
  user:
    exec:
      command: aws
      args: [eks, get-token]
YAML
printf '{}'
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	imported, e := s.ImportEKS(ctx, row, "private-cluster", EKSImportRequest{ClusterNameOverride: ptr(" imported "), DefaultNamespace: ptr(" default ")}, nil, root.ID)
	if e != nil {
		t.Fatal(e)
	}
	if imported.Name != "imported" || imported.Source != "eks" || imported.AWSAccountID == nil || *imported.AWSAccountID != a.ID || imported.KubeconfigPath == nil {
		t.Fatal(imported)
	}
	path := *imported.KubeconfigPath
	if filepath.Dir(path) != filepath.Join(s.dataDir, "kube") || !strings.HasSuffix(path, ".yaml") {
		t.Fatal(path)
	}
	if info, e := os.Stat(path); e != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, e)
	}
	cluster, e := k8s.NewClustersRepo(s.store).Get(ctx, imported.ID)
	if e != nil || cluster.ContextName != "imported" {
		t.Fatal(cluster, e)
	}
	if e := os.WriteFile(bin, []byte(strings.ReplaceAll(script, "command: aws", "command: sh")), 0700); e != nil {
		t.Fatal(e)
	}
	if _, e := s.ImportEKS(ctx, row, "private-cluster", EKSImportRequest{}, nil, root.ID); e == nil {
		t.Fatal("unsafe credential plugin registered")
	}
	files, e := os.ReadDir(filepath.Join(s.dataDir, "kube"))
	if e != nil || len(files) != 1 {
		t.Fatal("failed import leaked file", files, e)
	}
}
