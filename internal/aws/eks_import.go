package aws

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/access"
	"otto/internal/aws/normalize"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/k8s"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

type EKSImportRequest struct {
	ClusterNameOverride *string `json:"cluster_name_override"`
	DefaultNamespace    *string `json:"default_namespace"`
}
type ImportedEKSCluster struct {
	ID               string           `json:"id"`
	Name             string           `json:"name"`
	Source           string           `json:"source"`
	KubeconfigPath   *string          `json:"kubeconfig_path"`
	ContextName      string           `json:"context_name"`
	DefaultNamespace *string          `json:"default_namespace"`
	AWSAccountID     *string          `json:"aws_account_id"`
	Environment      Environment      `json:"environment"`
	Color            *string          `json:"color,omitempty"`
	Capabilities     json.RawMessage  `json:"capabilities,omitempty"`
	CreatedBy        *string          `json:"created_by"`
	CreatedAt        chronotime.Time  `json:"created_at"`
	UpdatedAt        chronotime.Time  `json:"updated_at"`
	LastUsedAt       *chronotime.Time `json:"last_used_at"`
}

func CheckGeneratedKubeconfig(path, alias string) error {
	raw, e := os.ReadFile(path)
	if e != nil {
		return core.Error{Kind: core.Internal, Detail: "read generated kubeconfig: " + e.Error()}
	}
	if !utf8.Valid(raw) {
		return core.Error{Kind: core.Internal, Detail: "read generated kubeconfig: stream did not contain valid UTF-8"}
	}
	cfg, e := k8s.ParseKubeconfigYAML(string(raw))
	if e != nil {
		return core.Error{Kind: core.Upstream, Detail: "generated kubeconfig is not valid YAML: " + e.Error()}
	}
	if e = k8s.CheckKubeconfig(cfg, &alias); e != nil {
		return invalid(e.Error())
	}
	return nil
}
func (s *Service) ImportEKS(ctx context.Context, a AccountRow, name string, req EKSImportRequest, region *string, creator string) (ImportedEKSCluster, error) {
	user, e := identity.New(s.store).Get(ctx, creator)
	if e != nil {
		return ImportedEKSCluster{}, e
	}
	if e = RequireSetupAuthority(ctx, user); e != nil {
		return ImportedEKSCluster{}, e
	}
	if e = normalize.ValidateClusterName(name); e != nil {
		return ImportedEKSCluster{}, e
	}
	resolved, e := ResolveRegion(a, region)
	if e != nil {
		return ImportedEKSCluster{}, e
	}
	alias := name
	if v := trimmed(req.ClusterNameOverride); v != nil {
		alias = *v
	}
	if len(alias) > 200 || strings.ContainsFunc(alias, func(c rune) bool { return unicode.IsControl(c) || unicode.IsSpace(c) }) {
		return ImportedEKSCluster{}, invalid("cluster_name_override must be a single token")
	}
	id := core.NewID()
	dir, e := OwnedDir(s.dataDir, "kube")
	if e != nil {
		return ImportedEKSCluster{}, e
	}
	path, e := OwnedFile(dir, id, "yaml")
	if e != nil {
		return ImportedEKSCluster{}, e
	}
	if _, e = s.Run(ctx, a, &resolved, []string{"eks", "update-kubeconfig", "--name", name, "--kubeconfig", path, "--alias", alias, "--region", resolved}); e != nil {
		_ = syscall.Unlink(path)
		return ImportedEKSCluster{}, e
	}
	info, e := os.Stat(path)
	if e != nil || !info.Mode().IsRegular() {
		return ImportedEKSCluster{}, core.Error{Kind: core.Upstream, Detail: "aws eks update-kubeconfig produced no kubeconfig file"}
	}
	if e = os.Chmod(path, 0600); e != nil {
		return ImportedEKSCluster{}, core.Error{Kind: core.Internal, Detail: "chmod kubeconfig: " + e.Error()}
	}
	if e = CheckGeneratedKubeconfig(path, alias); e != nil {
		_ = syscall.Unlink(path)
		return ImportedEKSCluster{}, e
	}
	params, _ := json.Marshal(map[string]any{"eks_region": resolved, "eks_cluster": name})
	row, e := k8s.NewClustersRepo(s.store).Create(ctx, k8s.NewCluster{ID: id, Name: alias, Source: k8s.EKS, KubeconfigPath: &path, ContextName: alias, DefaultNamespace: trimmed(req.DefaultNamespace), AWSAccountID: &a.ID, Environment: a.Environment, Params: params, CreatedBy: &creator})
	if e != nil {
		_ = syscall.Unlink(path)
		return ImportedEKSCluster{}, e
	}
	cap, e := access.NewGrantsRepo(s.store).CapabilityOf(ctx, user, access.Kubernetes)
	if e != nil {
		return ImportedEKSCluster{}, e
	}
	operations := []string{}
	if cap >= access.Admin {
		operations = append(operations, access.OperationsFor(access.K8sCluster)...)
	}
	if _, e = access.NewResourceAccessRepo(s.store).InitializeOwnerPolicy(ctx, access.K8sCluster, id, creator, operations, operations, access.AccessActor{RealUserID: creator}); e != nil {
		return ImportedEKSCluster{}, e
	}
	return ImportedEKSCluster{row.ID, row.Name, string(row.Source), row.KubeconfigPath, row.ContextName, row.DefaultNamespace, row.AWSAccountID, row.Environment, row.Color, row.Capabilities, row.CreatedBy, row.CreatedAt, row.UpdatedAt, row.LastUsedAt}, nil
}
