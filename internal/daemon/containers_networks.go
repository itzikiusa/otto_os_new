package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/spa"
)

const (
	containerStatusRoute   = "/api/v1/containers/status"
	containerNetworksRoute = "/api/v1/containers/networks"
	containerReadLimit     = 16 * 1024 * 1024
)

var containerInventoryRoutes = []authRoute{
	{containerStatusRoute, []string{http.MethodGet, http.MethodHead}},
	{containerNetworksRoute, []string{http.MethodGet, http.MethodHead}},
	{containerListRoute, []string{http.MethodGet, http.MethodHead}},
	{containerStatsRoute, []string{http.MethodGet, http.MethodHead}},
	{containerLogsRoute, []string{http.MethodGet, http.MethodHead}},
}

type containerInventory struct {
	selectedContext string
	dockerHost      string
	dockerCLIHome   *string
	dockerCLIPath   string
	grants          *access.GrantsRepo
	worker          *containerReadWorker
	previewNetworks bool
	inflight        chan struct{}
}

func newContainerInventory(dataDir, tempDir string, home *string, lookup func(string) (string, bool), grants *access.GrantsRepo, packages *spa.FirstPartyPluginUI) *containerInventory {
	dockerHost, _ := lookup("DOCKER_HOST")
	cliPath, _ := lookup("PATH")
	enableNetworks, _ := lookup("OTTO_CONTAINERS_GO_NETWORKS")
	return &containerInventory{
		selectedContext: filepath.Join(dataDir, "containers-context.json"),
		dockerHost:      dockerHost,
		dockerCLIHome:   home,
		dockerCLIPath:   cliPath,
		grants:          grants,
		worker:          &containerReadWorker{packages: packages, tempDir: tempDir, slot: make(chan struct{}, 1)},
		previewNetworks: containersInstalledOnly || enableNetworks == "1",
		inflight:        make(chan struct{}, 16),
	}
}

func (h *containerInventory) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	caller, ok := r.Context().Value(resolvedFeatureKey{}).(auth.Context)
	if !ok {
		WriteProblem(w, core.Error{Kind: core.Unauthorized})
		return
	}
	// Source policy treats HEAD as Edit, although the engine reads with GET.
	need := access.View
	if r.Method == http.MethodHead {
		need = access.Edit
	}
	if err := h.grants.CheckGlobal(r.Context(), caller.EffectiveUser, access.Containers, need, "requires containers:"+need.String()); err != nil {
		WriteProblem(w, err)
		return
	}

	input, err := containerOperation(w, r)
	if err != nil {
		WriteProblem(w, err)
		return
	}
	if input.Operation == "" {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	select {
	case h.inflight <- struct{}{}:
		defer func() { <-h.inflight }()
	case <-ctx.Done():
		WriteProblem(w, core.Error{Kind: core.Upstream, Detail: "Docker inventory admission timed out"})
		return
	}
	name, socket := h.selectedEndpoint()
	if input.Operation == "status" {
		result, err := h.readContainerStatus(ctx, name, socket)
		if err != nil {
			WriteProblem(w, err)
			return
		}
		writeContainerRead(w, r, result)
		return
	}
	if socket == "" {
		WriteProblem(w, core.Error{Kind: core.Upstream, Detail: "no local Docker socket is selected"})
		return
	}
	input.Socket = socket
	var output any
	switch input.Operation {
	case "list":
		output, err = h.listContainers(ctx, socket, *input.All)
	case "networks":
		output, err = h.listNetworks(ctx, socket)
	case "stats":
		output, err = h.containerStats(ctx, socket, input.ID)
	case "logs":
		output, err = h.containerLogs(ctx, input)
	}
	if err != nil {
		WriteProblem(w, err)
		return
	}
	writeContainerRead(w, r, output)
}

func containerOperation(w http.ResponseWriter, r *http.Request) (containerReadInput, error) {
	switch {
	case r.URL.Path == containerListRoute:
		all, ok := containerListAll(w, r)
		if !ok {
			return containerReadInput{}, nil
		}
		return containerReadInput{Operation: "list", All: &all}, nil
	case r.URL.Path == containerStatusRoute:
		return containerReadInput{Operation: "status"}, nil
	case r.URL.Path == containerNetworksRoute:
		return containerReadInput{Operation: "networks"}, nil
	case strings.HasSuffix(r.URL.Path, "/stats"):
		id, err := containerReadID(r.URL.EscapedPath(), "/stats")
		return containerReadInput{Operation: "stats", ID: id}, err
	case strings.HasSuffix(r.URL.Path, "/logs"):
		id, err := containerReadID(r.URL.EscapedPath(), "/logs")
		if err != nil {
			return containerReadInput{}, err
		}
		return containerLogsInput(w, r, id)
	default:
		return containerReadInput{}, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()}
	}
}

func writeContainerRead(w http.ResponseWriter, r *http.Request, value any) {
	var output bytes.Buffer
	encoder := json.NewEncoder(&output)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		WriteProblem(w, err)
		return
	}
	body := output.Bytes()[:output.Len()-1]
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// Honor the explicit saved Otto context before a captured, explicit Unix
// DOCKER_HOST. Requests cannot choose endpoints or trigger ambient discovery.
func (h *containerInventory) selectedEndpoint() (string, string) {
	if name, socket := savedContainerEndpoint(h.selectedContext); socket != "" {
		return name, socket
	}
	if host, ok := strings.CutPrefix(h.dockerHost, "unix://"); ok {
		if socket := normalizeContainerSocket(host); socket != "" {
			return "docker-host", socket
		}
	}
	return "default", ""
}

func savedContainerEndpoint(path string) (string, string) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", ""
	}
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", ""
	}
	const maxSelection = 16 * 1024
	body, err := io.ReadAll(io.LimitReader(f, maxSelection+1))
	if err != nil || len(body) > maxSelection || !utf8.Valid(body) {
		return "", ""
	}
	fields, ok := uniqueSavedPlanObject(body)
	if !ok {
		return "", ""
	}
	var name, socket *string
	if json.Unmarshal(fields["name"], &name) != nil || name == nil ||
		json.Unmarshal(fields["socket_path"], &socket) != nil || socket == nil {
		return "", ""
	}
	return *name, normalizeContainerSocket(*socket)
}

func normalizeContainerSocket(raw string) string {
	path := strings.TrimPrefix(strings.TrimSpace(raw), "unix://")
	if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
		return ""
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == ".." {
			return ""
		}
	}
	return path
}

func (h *containerInventory) listNetworks(ctx context.Context, socket string) (containerNetworksResponse, error) {
	var rows []any
	if h.previewNetworks {
		rows = decodeContainerNetworks(h.worker.read(ctx, containerReadInput{Operation: "networks", Socket: socket}))
	}
	if rows == nil {
		return readBuiltinContainerNetworks(ctx, socket)
	}
	return projectContainerNetworks(rows), nil
}

func decodeContainerNetworks(body []byte) []any {
	var rows []any
	if !utf8.Valid(body) || json.Unmarshal(body, &rows) != nil {
		return nil
	}
	return rows
}

type containerNetworkMember struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	IPv4Address string `json:"ipv4_address"`
}

type containerNetwork struct {
	ID         string                   `json:"id"`
	ShortID    string                   `json:"short_id"`
	Name       string                   `json:"name"`
	Driver     string                   `json:"driver"`
	Scope      string                   `json:"scope"`
	Internal   bool                     `json:"internal"`
	Attachable bool                     `json:"attachable"`
	BuiltIn    bool                     `json:"built_in"`
	Subnet     string                   `json:"subnet,omitempty"`
	Gateway    string                   `json:"gateway,omitempty"`
	Created    string                   `json:"created,omitempty"`
	Containers []containerNetworkMember `json:"containers"`
	Labels     map[string]string        `json:"labels"`
}

type containerNetworksResponse struct {
	Networks []containerNetwork `json:"networks"`
}

func projectContainerNetworks(rows []any) containerNetworksResponse {
	networks := make([]containerNetwork, 0, len(rows))
	for _, row := range rows {
		o, _ := row.(map[string]any)
		id, name := dockerNetworkString(o, "Id"), dockerNetworkString(o, "Name")
		scope := dockerNetworkString(o, "Scope")
		if scope == "" {
			scope = "local"
		}
		internal, _ := o["Internal"].(bool)
		attachable, _ := o["Attachable"].(bool)
		n := containerNetwork{
			ID: id, ShortID: shortNetworkID(id), Name: name,
			Driver: dockerNetworkString(o, "Driver"), Scope: scope, Internal: internal,
			Attachable: attachable, BuiltIn: name == "bridge" || name == "host" || name == "none",
			Created: dockerNetworkString(o, "Created"), Containers: dockerNetworkMembers(o["Containers"]),
			Labels: make(map[string]string),
		}
		if ipam, ok := o["IPAM"].(map[string]any); ok {
			if config, ok := ipam["Config"].([]any); ok && len(config) > 0 {
				first, _ := config[0].(map[string]any)
				n.Subnet = dockerNetworkString(first, "Subnet")
				n.Gateway = dockerNetworkString(first, "Gateway")
			}
		}
		if labels, ok := o["Labels"].(map[string]any); ok {
			for k, v := range labels {
				if label, ok := v.(string); ok {
					n.Labels[k] = label
				}
			}
		}
		networks = append(networks, n)
	}
	sort.SliceStable(networks, func(i, j int) bool {
		if networks[i].BuiltIn != networks[j].BuiltIn {
			return !networks[i].BuiltIn
		}
		return networks[i].Name < networks[j].Name
	})
	return containerNetworksResponse{Networks: networks}
}

func dockerNetworkMembers(raw any) []containerNetworkMember {
	objects, _ := raw.(map[string]any)
	ids := make([]string, 0, len(objects))
	for id := range objects {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	members := make([]containerNetworkMember, 0, len(ids))
	for _, id := range ids {
		o, _ := objects[id].(map[string]any)
		members = append(members, containerNetworkMember{
			ID: shortNetworkID(id), Name: dockerNetworkString(o, "Name"),
			IPv4Address: dockerNetworkString(o, "IPv4Address"),
		})
	}
	sort.SliceStable(members, func(i, j int) bool { return members[i].Name < members[j].Name })
	return members
}

func dockerNetworkString(o map[string]any, key string) string {
	s, _ := o[key].(string)
	return strings.TrimSpace(s)
}

func shortNetworkID(id string) string {
	return takeNetworkRunes(strings.TrimPrefix(id, "sha256:"), 12)
}

func takeNetworkRunes(s string, count int) string {
	for i := range s {
		if count == 0 {
			return s[:i]
		}
		count--
	}
	return s
}
