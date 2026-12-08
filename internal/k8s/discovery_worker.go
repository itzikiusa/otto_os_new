package k8s

import "context"

const maxDiscoveryWorkerRecords = 512

// DiscoveryFacts admits only keys needed for the context-to-cluster join.
type DiscoveryFacts struct {
	Current      string                `json:"current"`
	Contexts     []DiscoveryContextKey `json:"contexts"`
	ClusterNames []string              `json:"cluster_names"`
}

type DiscoveryContextKey struct {
	Name    string `json:"name"`
	Cluster string `json:"cluster"`
}

type DiscoveryLink struct {
	Current     bool `json:"current"`
	ServerIndex int  `json:"server_index"`
}

type DiscoveryProjector func(context.Context, DiscoveryFacts) ([]DiscoveryLink, bool)

func projectConfigView(ctx context.Context, value any, path string, project DiscoveryProjector) ([]DiscoveredContext, bool) {
	contexts, clusters := arrAt(value, "/contexts"), arrAt(value, "/clusters")
	if len(contexts)+len(clusters) > maxDiscoveryWorkerRecords {
		return nil, false
	}
	facts := DiscoveryFacts{
		Current:      strAt(value, "/current-context"),
		Contexts:     make([]DiscoveryContextKey, 0, len(contexts)),
		ClusterNames: make([]string, 0, len(clusters)),
	}
	rows := make([]DiscoveredContext, 0, len(contexts))
	for _, item := range contexts {
		name := stringAt(item, "/name")
		if name == nil {
			continue
		}
		cluster := strAt(item, "/context/cluster")
		facts.Contexts = append(facts.Contexts, DiscoveryContextKey{Name: *name, Cluster: cluster})
		rows = append(rows, DiscoveredContext{
			Name: *name, Cluster: cluster, User: strAt(item, "/context/user"),
			Namespace: stringAt(item, "/context/namespace"), KubeconfigPath: path,
		})
	}
	servers := make([]*string, 0, len(clusters))
	for _, item := range clusters {
		name, server := stringAt(item, "/name"), stringAt(item, "/cluster/server")
		if name != nil && server != nil {
			facts.ClusterNames = append(facts.ClusterNames, *name)
			servers = append(servers, server)
		}
	}

	links, ok := project(ctx, facts)
	if !ok || len(links) != len(rows) {
		return nil, false
	}
	for i, link := range links {
		index := link.ServerIndex
		if index < -1 || index >= len(servers) ||
			(index >= 0 && facts.ClusterNames[index] != rows[i].Cluster) {
			return nil, false
		}
		if index >= 0 {
			rows[i].Server = servers[index]
		}
		rows[i].Current = link.Current
	}
	return rows, true
}
