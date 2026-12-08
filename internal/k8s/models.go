package k8s

import (
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/connectionsrepo"
)

type ClusterSource string

const (
	Kubeconfig ClusterSource = "kubeconfig"
	Imported   ClusterSource = "imported"
	EKS        ClusterSource = "eks"
)

func (s ClusterSource) OttoOwnedKubeconfig() bool { return s == Imported || s == EKS }
func ParseClusterSource(s string) (ClusterSource, bool) {
	v := ClusterSource(s)
	return v, v == Kubeconfig || v == Imported || v == EKS
}

type Cluster struct {
	ID               string                      `json:"id"`
	Name             string                      `json:"name"`
	Source           ClusterSource               `json:"source"`
	KubeconfigPath   *string                     `json:"kubeconfig_path,omitempty"`
	ContextName      string                      `json:"context_name"`
	DefaultNamespace *string                     `json:"default_namespace,omitempty"`
	AWSAccountID     *string                     `json:"aws_account_id,omitempty"`
	Environment      connectionsrepo.Environment `json:"environment"`
	Color            *string                     `json:"color,omitempty"`
	KnownNamespaces  []string                    `json:"known_namespaces"`
	Params           json.RawMessage             `json:"params"`
	Capabilities     json.RawMessage             `json:"capabilities,omitempty"`
	CreatedBy        *string                     `json:"created_by"`
	CreatedAt        chronotime.Time             `json:"created_at"`
	UpdatedAt        chronotime.Time             `json:"updated_at"`
	LastUsedAt       *chronotime.Time            `json:"last_used_at,omitempty"`
}

type NewCluster struct {
	ID, Name                       string
	Source                         ClusterSource
	KubeconfigPath                 *string
	ContextName                    string
	DefaultNamespace, AWSAccountID *string
	Environment                    connectionsrepo.Environment
	Color                          *string
	Params                         json.RawMessage
	CreatedBy                      *string
}
type ClusterPatch struct {
	Name             *string
	KubeconfigPath   **string
	ContextName      *string
	DefaultNamespace **string
	Environment      *connectionsrepo.Environment
	Color            **string
	KnownNamespaces  *[]string
}
