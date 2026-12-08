package k8s

type Kind string

const (
	Pods         Kind = "pods"
	Deployments  Kind = "deployments"
	StatefulSets Kind = "statefulsets"
	DaemonSets   Kind = "daemonsets"
	ReplicaSets  Kind = "replicasets"
	Jobs         Kind = "jobs"
	CronJobs     Kind = "cronjobs"
	Services     Kind = "services"
	Ingresses    Kind = "ingresses"
	ConfigMaps   Kind = "configmaps"
	Secrets      Kind = "secrets"
	PVCs         Kind = "pvcs"
	HPAs         Kind = "hpas"
	Rollouts     Kind = "rollouts"
	Applications Kind = "applications"
	Events       Kind = "events"
	Nodes        Kind = "nodes"
	Namespaces   Kind = "namespaces"
)

func ParseKind(s string) (Kind, bool) {
	aliases := map[string]Kind{"pods": Pods, "pod": Pods, "po": Pods, "deployments": Deployments, "deployment": Deployments, "deploy": Deployments, "statefulsets": StatefulSets, "statefulset": StatefulSets, "sts": StatefulSets, "daemonsets": DaemonSets, "daemonset": DaemonSets, "ds": DaemonSets, "replicasets": ReplicaSets, "replicaset": ReplicaSets, "rs": ReplicaSets, "jobs": Jobs, "job": Jobs, "cronjobs": CronJobs, "cronjob": CronJobs, "cj": CronJobs, "services": Services, "service": Services, "svc": Services, "ingresses": Ingresses, "ingress": Ingresses, "ing": Ingresses, "configmaps": ConfigMaps, "configmap": ConfigMaps, "cm": ConfigMaps, "secrets": Secrets, "secret": Secrets, "pvcs": PVCs, "pvc": PVCs, "persistentvolumeclaims": PVCs, "hpas": HPAs, "hpa": HPAs, "horizontalpodautoscalers": HPAs, "rollouts": Rollouts, "rollout": Rollouts, "ro": Rollouts, "applications": Applications, "application": Applications, "app": Applications, "apps": Applications, "events": Events, "event": Events, "ev": Events, "nodes": Nodes, "node": Nodes, "no": Nodes, "namespaces": Namespaces, "namespace": Namespaces, "ns": Namespaces}
	v, ok := aliases[asciiLower(trim(s))]
	return v, ok
}
func (k Kind) KubectlResource() string {
	switch k {
	case PVCs:
		return "persistentvolumeclaims"
	case HPAs:
		return "horizontalpodautoscalers"
	case Rollouts:
		return "rollouts.argoproj.io"
	case Applications:
		return "applications.argoproj.io"
	}
	return string(k)
}
func (k Kind) Namespaced() bool { return k != Nodes && k != Namespaces }
func KindFromK8s(s string) (Kind, bool) {
	v, ok := map[string]Kind{"Deployment": Deployments, "StatefulSet": StatefulSets, "DaemonSet": DaemonSets, "Rollout": Rollouts, "Pod": Pods, "CronJob": CronJobs}[s]
	return v, ok
}

type Health string

const (
	HealthOK          Health = "ok"
	HealthWarn        Health = "warn"
	HealthBad         Health = "bad"
	HealthProgressing Health = "progressing"
)

type Row struct {
	Name            string            `json:"name"`
	Namespace       string            `json:"namespace"`
	Kind            string            `json:"kind"`
	Status          string            `json:"status"`
	Ready           *string           `json:"ready,omitempty"`
	Restarts        *int64            `json:"restarts,omitempty"`
	AgeSeconds      int64             `json:"age_seconds"`
	CreatedAt       *int64            `json:"created_at,omitempty"`
	UID             string            `json:"-"`
	ResourceVersion string            `json:"-"`
	Node            *string           `json:"node,omitempty"`
	IP              *string           `json:"ip,omitempty"`
	CPU             *int64            `json:"cpu,omitempty"`
	Mem             *int64            `json:"mem,omitempty"`
	Images          []string          `json:"images,omitempty"`
	Labels          map[string]string `json:"labels"`
	Extra           map[string]string `json:"extra"`
	Health          *Health           `json:"health,omitempty"`
}
type NodeRow struct {
	Name        string            `json:"name"`
	Status      string            `json:"status"`
	Roles       string            `json:"roles"`
	Version     string            `json:"version"`
	CPUCapacity int64             `json:"cpu_capacity"`
	MemCapacity int64             `json:"mem_capacity"`
	CPUUsage    *int64            `json:"cpu_usage,omitempty"`
	MemUsage    *int64            `json:"mem_usage,omitempty"`
	AgeSeconds  int64             `json:"age_seconds"`
	Labels      map[string]string `json:"labels"`
}
type NamespaceRow struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	AgeSeconds int64  `json:"age_seconds"`
}
type ContainerRow struct {
	Name     string `json:"name"`
	Image    string `json:"image"`
	Ready    bool   `json:"ready"`
	State    string `json:"state"`
	Restarts int64  `json:"restarts"`
	Init     bool   `json:"init"`
}
type EventRow struct {
	Kind     string  `json:"type"`
	Reason   string  `json:"reason"`
	Message  string  `json:"message"`
	Count    int64   `json:"count"`
	LastSeen *string `json:"last_seen,omitempty"`
}
type ContainerMetrics struct {
	Name          string `json:"name"`
	CPUMillicores int64  `json:"cpu_millicores"`
	MemBytes      int64  `json:"mem_bytes"`
}
type PodMetrics struct {
	Name          string             `json:"name"`
	Namespace     string             `json:"namespace"`
	CPUMillicores int64              `json:"cpu_millicores"`
	MemBytes      int64              `json:"mem_bytes"`
	Containers    []ContainerMetrics `json:"containers"`
}
