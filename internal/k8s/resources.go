package k8s

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"otto/internal/chronotime"
)

func put(r *Row, key string, v any) { r.Extra[key] = fmt.Sprint(v) }
func putString(r *Row, key string, v *string) {
	if v != nil {
		put(r, key, *v)
	}
}
func putInt(r *Row, key string, v *int64) {
	if v != nil {
		put(r, key, *v)
	}
}
func setRowState(r *Row, status string, health Health) {
	r.Status = status
	r.Health = optional(health)
}
func firstString(v any, paths ...string) *string {
	for _, path := range paths {
		if s := stringAt(v, path); s != nil {
			return s
		}
	}
	return nil
}
func stringOr(p *string, fallback string) string {
	if p != nil {
		return *p
	}
	return fallback
}

var badReasons = []string{"CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "InvalidImageName", "CreateContainerConfigError", "CreateContainerError", "RunContainerError", "Error", "OOMKilled", "Evicted", "Failed", "DeadlineExceeded"}

func Normalize(kind Kind, item any, now chronotime.Time) Row {
	r := Row{Name: strAt(item, "/metadata/name"), Namespace: strAt(item, "/metadata/namespace"), Kind: string(kind), AgeSeconds: age(item, "/metadata/creationTimestamp", now), CreatedAt: created(item, "/metadata/creationTimestamp"), UID: strAt(item, "/metadata/uid"), ResourceVersion: strAt(item, "/metadata/resourceVersion"), Labels: stringMap(mapAt(item, "/metadata/labels")), Extra: map[string]string{}}
	switch kind {
	case Pods:
		normalizePod(&r, item)
	case Deployments, StatefulSets, DaemonSets, ReplicaSets:
		desired := intDefault(item, "/spec/replicas", 1)
		updated := intDefault(item, "/status/updatedReplicas", 0)
		ready := intDefault(item, "/status/readyReplicas", 0)
		available := intDefault(item, "/status/availableReplicas", 0)
		paused := false
		switch kind {
		case Deployments:
			paused = boolAt(item, "/spec/paused")
		case StatefulSets:
			available = intDefault(item, "/status/availableReplicas", ready)
		case DaemonSets:
			desired = intDefault(item, "/status/desiredNumberScheduled", 0)
			updated = intDefault(item, "/status/updatedNumberScheduled", 0)
			ready = intDefault(item, "/status/numberReady", 0)
			available = intDefault(item, "/status/numberAvailable", 0)
		case ReplicaSets:
			desired = intDefault(item, "/spec/replicas", 0)
			updated = intDefault(item, "/status/replicas", 0)
		}
		workload(&r, desired, updated, ready, available, paused)
		if kind == Deployments {
			stalled := false
			for _, c := range arrAt(item, "/status/conditions") {
				if strAt(c, "/type") == "Progressing" && strAt(c, "/status") == "False" {
					stalled = true
				}
			}
			if stalled && desired > 0 {
				setRowState(&r, "Failed", HealthBad)
				for _, c := range arrAt(item, "/status/conditions") {
					if strAt(c, "/type") == "Progressing" {
						putString(&r, "reason", stringAt(c, "/reason"))
						break
					}
				}
			}
		}
		if kind == DaemonSets {
			if r.Status == "ScaledDown" {
				r.Status = "NoNodes"
			}
			putInt(&r, "misscheduled", intAt(item, "/status/numberMisscheduled"))
		}
		if kind == ReplicaSets && desired == 0 {
			setRowState(&r, "Inactive", HealthOK)
		}
		r.Images = images(item)
		putString(&r, "selector", LabelSelector(item))
	case Jobs:
		completions, succeeded, failed, active := intDefault(item, "/spec/completions", 1), intDefault(item, "/status/succeeded", 0), intDefault(item, "/status/failed", 0), intDefault(item, "/status/active", 0)
		cond := func(t string) bool {
			for _, c := range arrAt(item, "/status/conditions") {
				if strAt(c, "/type") == t && strAt(c, "/status") == "True" {
					return true
				}
			}
			return false
		}
		switch {
		case cond("Complete"):
			setRowState(&r, "Complete", HealthOK)
		case cond("Failed"):
			setRowState(&r, "Failed", HealthBad)
		case active > 0:
			setRowState(&r, "Running", HealthProgressing)
		case boolAt(item, "/spec/suspend"):
			setRowState(&r, "Suspended", HealthWarn)
		default:
			setRowState(&r, "Pending", HealthProgressing)
		}
		r.Ready = optional(fmt.Sprintf("%d/%d", succeeded, completions))
		put(&r, "completions", *r.Ready)
		put(&r, "active", active)
		put(&r, "failed", failed)
		start, end := timeAt(item, "/status/startTime"), timeAt(item, "/status/completionTime")
		if start != nil && end != nil {
			put(&r, "duration_seconds", end.Sub(*start).NumSeconds())
		}
		r.Images = images(item)
		putString(&r, "selector", LabelSelector(item))
	case CronJobs:
		suspended, active := boolAt(item, "/spec/suspend"), len(arrAt(item, "/status/active"))
		if suspended {
			setRowState(&r, "Suspended", HealthWarn)
		} else if active > 0 {
			setRowState(&r, "Active", HealthOK)
		} else {
			setRowState(&r, "Scheduled", HealthOK)
		}
		putString(&r, "schedule", stringAt(item, "/spec/schedule"))
		put(&r, "suspend", suspended)
		put(&r, "active", active)
		putString(&r, "last_schedule", stringAt(item, "/status/lastScheduleTime"))
		putString(&r, "last_successful", stringAt(item, "/status/lastSuccessfulTime"))
		r.Images = images(item)
	case Services:
		ty := strDefault(item, "/spec/type", "ClusterIP")
		ports, external := []string{}, []string{}
		for _, p := range arrAt(item, "/spec/ports") {
			port, protocol := intDefault(p, "/port", 0), strDefault(p, "/protocol", "TCP")
			if n := intAt(p, "/nodePort"); n != nil {
				ports = append(ports, fmt.Sprintf("%d:%d/%s", port, *n, protocol))
			} else {
				ports = append(ports, fmt.Sprintf("%d/%s", port, protocol))
			}
		}
		for _, v := range arrAt(item, "/status/loadBalancer/ingress") {
			if s := firstString(v, "/ip", "/hostname"); s != nil {
				external = append(external, *s)
			}
		}
		for _, v := range arrAt(item, "/spec/externalIPs") {
			if s, ok := v.(string); ok {
				external = append(external, s)
			}
		}
		setRowState(&r, ty, HealthOK)
		if ty == "LoadBalancer" && len(external) == 0 {
			r.Health = optional(HealthProgressing)
		}
		r.IP = stringAt(item, "/spec/clusterIP")
		put(&r, "type", ty)
		put(&r, "ports", strings.Join(ports, ","))
		if len(external) > 0 {
			put(&r, "external_ip", strings.Join(external, ","))
		}
		selector := stringMap(mapAt(item, "/spec/selector"))
		if len(selector) > 0 {
			pairs := []string{}
			for _, key := range sortedKeys(selector) {
				pairs = append(pairs, key+"="+selector[key])
			}
			put(&r, "selector", strings.Join(pairs, ","))
		}
	case Ingresses:
		hosts, address := []string{}, []string{}
		for _, v := range arrAt(item, "/spec/rules") {
			if s := stringAt(v, "/host"); s != nil {
				hosts = append(hosts, *s)
			}
		}
		for _, v := range arrAt(item, "/status/loadBalancer/ingress") {
			if s := firstString(v, "/ip", "/hostname"); s != nil {
				address = append(address, *s)
			}
		}
		if len(address) == 0 {
			setRowState(&r, "Pending", HealthProgressing)
		} else {
			setRowState(&r, "Ready", HealthOK)
		}
		putString(&r, "class", stringAt(item, "/spec/ingressClassName"))
		hostText := "*"
		if len(hosts) > 0 {
			hostText = strings.Join(hosts, ",")
		}
		put(&r, "hosts", hostText)
		put(&r, "address", strings.Join(address, ","))
		put(&r, "tls", len(arrAt(item, "/spec/tls")) > 0)
	case ConfigMaps, Secrets:
		keys := append(sortedKeys(mapAt(item, "/data")), sortedKeys(mapAt(item, "/binaryData"))...)
		sort.Strings(keys)
		setRowState(&r, fmt.Sprintf("%d keys", len(keys)), HealthOK)
		if len(keys) == 1 {
			r.Status = "1 key"
		}
		if kind == Secrets {
			r.Status = strDefault(item, "/type", "Opaque")
			put(&r, "type", r.Status)
		}
		put(&r, "keys", strings.Join(keys, ","))
		put(&r, "key_count", len(keys))
	case PVCs:
		phase := strDefault(item, "/status/phase", "Unknown")
		health := HealthWarn
		switch phase {
		case "Bound":
			health = HealthOK
		case "Pending":
			health = HealthProgressing
		case "Lost":
			health = HealthBad
		}
		setRowState(&r, phase, health)
		putString(&r, "storage_class", stringAt(item, "/spec/storageClassName"))
		putString(&r, "volume", stringAt(item, "/spec/volumeName"))
		putString(&r, "capacity", firstString(item, "/status/capacity/storage", "/spec/resources/requests/storage"))
		modes := []string{}
		for _, v := range arrAt(item, "/spec/accessModes") {
			if s, ok := v.(string); ok {
				modes = append(modes, s)
			}
		}
		put(&r, "access_modes", strings.Join(modes, ","))
	case HPAs:
		normalizeHPA(&r, item)
	case Rollouts:
		desired, ready, updated, available := intDefault(item, "/spec/replicas", 1), intDefault(item, "/status/readyReplicas", 0), intDefault(item, "/status/updatedReplicas", 0), intDefault(item, "/status/availableReplicas", 0)
		paused, phase := boolAt(item, "/spec/paused"), strAt(item, "/status/phase")
		strategy := "unknown"
		if _, ok := valueAt(item, "/spec/strategy/canary"); ok {
			strategy = "canary"
		} else if _, ok = valueAt(item, "/spec/strategy/blueGreen"); ok {
			strategy = "blueGreen"
		}
		r.Ready = optional(fmt.Sprintf("%d/%d", ready, desired))
		status := phase
		if status == "" {
			status = "Unknown"
			if paused {
				status = "Paused"
			}
		}
		health := HealthWarn
		switch status {
		case "Healthy":
			health = HealthOK
		case "Degraded":
			health = HealthBad
		case "Progressing":
			health = HealthProgressing
		}
		setRowState(&r, status, health)
		put(&r, "strategy", strategy)
		put(&r, "phase", phase)
		if strategy == "canary" {
			put(&r, "step", fmt.Sprintf("%d/%d", intDefault(item, "/status/currentStepIndex", 0), len(arrAt(item, "/spec/strategy/canary/steps"))))
		}
		putInt(&r, "weight", intAt(item, "/status/canary/weights/canary/weight"))
		put(&r, "paused", paused)
		putString(&r, "message", stringAt(item, "/status/message"))
		put(&r, "desired", desired)
		put(&r, "updated", updated)
		put(&r, "ready", ready)
		put(&r, "available", available)
		r.Images = images(item)
	case Applications:
		sync, health, operation := strDefault(item, "/status/sync/status", "Unknown"), strDefault(item, "/status/health/status", "Unknown"), stringAt(item, "/status/operationState/phase")
		h := HealthWarn
		switch {
		case operation != nil && *operation == "Running":
			h = HealthProgressing
		case health == "Healthy" && sync == "Synced":
			h = HealthOK
		case health == "Degraded" || health == "Missing":
			h = HealthBad
		case health == "Progressing":
			h = HealthProgressing
		}
		setRowState(&r, health, h)
		revision := []rune(strAt(item, "/status/sync/revision"))
		if len(revision) > 8 {
			revision = revision[:8]
		}
		put(&r, "sync", sync)
		put(&r, "health", health)
		put(&r, "revision", string(revision))
		for key, path := range map[string]string{"repo": "/spec/source/repoURL", "path": "/spec/source/path", "target_revision": "/spec/source/targetRevision", "dest_ns": "/spec/destination/namespace", "project": "/spec/project"} {
			putString(&r, key, stringAt(item, path))
		}
		putString(&r, "operation", operation)
	case Events:
		ty := strDefault(item, "/type", "Normal")
		last := firstString(item, "/lastTimestamp", "/eventTime", "/series/lastObservedTime", "/metadata/creationTimestamp")
		if last != nil {
			if t, e := chronotime.ParseRFC3339(*last); e == nil {
				r.AgeSeconds = now.Sub(t).NumSeconds()
				if r.AgeSeconds < 0 {
					r.AgeSeconds = 0
				}
				r.CreatedAt = optional(t.Unix())
			}
		}
		setRowState(&r, ty, HealthOK)
		if ty == "Warning" {
			r.Health = optional(HealthWarn)
		}
		putString(&r, "reason", stringAt(item, "/reason"))
		putString(&r, "message", stringAt(item, "/message"))
		put(&r, "object", strAt(item, "/involvedObject/kind")+"/"+strAt(item, "/involvedObject/name"))
		count := intAt(item, "/count")
		if count == nil {
			count = intAt(item, "/series/count")
		}
		if count == nil {
			count = optional(int64(1))
		}
		putInt(&r, "count", count)
		putString(&r, "last_seen", last)
		putString(&r, "source", firstString(item, "/source/component", "/reportingComponent"))
	case Nodes:
		n := NormalizeNode(item, now)
		setRowState(&r, n.Status, HealthBad)
		if strings.HasPrefix(n.Status, "Ready") {
			r.Health = optional(HealthOK)
		}
		put(&r, "roles", n.Roles)
		put(&r, "version", n.Version)
	case Namespaces:
		setRowState(&r, strAt(item, "/status/phase"), HealthWarn)
		if r.Status == "Active" {
			r.Health = optional(HealthOK)
		}
	}
	return r
}
func containerReason(v any) *string {
	return firstString(v, "/state/waiting/reason", "/state/terminated/reason")
}
func normalizePod(r *Row, item any) {
	phase := strDefault(item, "/status/phase", "Unknown")
	statuses, init := arrAt(item, "/status/containerStatuses"), arrAt(item, "/status/initContainerStatuses")
	total := len(arrAt(item, "/spec/containers"))
	if len(statuses) > total {
		total = len(statuses)
	}
	ready := 0
	restarts := int64(0)
	var bad, initBad, waiting, message *string
	for _, s := range statuses {
		if boolAt(s, "/ready") {
			ready++
		}
		restarts += intDefault(s, "/restartCount", 0)
		if reason := containerReason(s); bad == nil && reason != nil && hasString(badReasons, *reason) {
			bad = reason
		}
		if waiting == nil {
			waiting = stringAt(s, "/state/waiting/reason")
		}
		if message == nil {
			message = stringAt(s, "/state/waiting/message")
		}
	}
	done := 0
	for _, s := range init {
		restarts += intDefault(s, "/restartCount", 0)
		if reason := containerReason(s); initBad == nil && reason != nil && hasString(badReasons, *reason) {
			initBad = reason
		}
		if _, ok := valueAt(s, "/state/terminated"); ok {
			done++
		}
	}
	status := phase
	_, deleting := valueAt(item, "/metadata/deletionTimestamp")
	switch {
	case deleting:
		status = "Terminating"
	case bad != nil:
		status = *bad
	case initBad != nil:
		status = "Init:" + *initBad
	case done < len(init) && phase == "Pending":
		status = fmt.Sprintf("Init:%d/%d", done, len(init))
	case waiting != nil && (phase == "Pending" || phase == "Running"):
		status = *waiting
	case phase == "Succeeded":
		status = "Completed"
	}
	if phase == "Failed" {
		if reason := stringAt(item, "/status/reason"); reason != nil {
			status = *reason
		}
	}
	initFailure := false
	if strings.HasPrefix(status, "Init:") {
		for _, reason := range badReasons {
			if strings.HasSuffix(status, reason) {
				initFailure = true
			}
		}
	}
	health := HealthWarn
	switch {
	case status == "Completed" || status == "Running" && total > 0 && ready == total:
		health = HealthOK
	case hasString(badReasons, status) || initFailure || phase == "Failed":
		health = HealthBad
	case status == "Pending" || status == "ContainerCreating" || status == "PodInitializing" || strings.HasPrefix(status, "Init:"):
		health = HealthProgressing
	}
	setRowState(r, status, health)
	r.Ready = optional(fmt.Sprintf("%d/%d", ready, total))
	r.Restarts = &restarts
	r.Node = stringAt(item, "/spec/nodeName")
	r.IP = stringAt(item, "/status/podIP")
	r.Images = images(item)
	put(r, "phase", phase)
	putString(r, "qos", stringAt(item, "/status/qosClass"))
	put(r, "containers", total)
	putString(r, "message", message)
}
func workload(r *Row, desired, updated, ready, available int64, paused bool) {
	r.Ready = optional(fmt.Sprintf("%d/%d", ready, desired))
	put(r, "desired", desired)
	put(r, "updated", updated)
	put(r, "ready", ready)
	put(r, "available", available)
	if paused {
		put(r, "paused", true)
	}
	switch {
	case desired == 0:
		setRowState(r, "ScaledDown", HealthWarn)
	case paused:
		setRowState(r, "Paused", HealthWarn)
	case available >= desired && updated >= desired && ready >= desired:
		setRowState(r, "Available", HealthOK)
	case available == 0:
		setRowState(r, "Unavailable", HealthBad)
	case updated < desired:
		setRowState(r, "Updating", HealthProgressing)
	default:
		setRowState(r, "Progressing", HealthProgressing)
	}
}
func normalizeHPA(r *Row, item any) {
	min, max, current := intDefault(item, "/spec/minReplicas", 1), intDefault(item, "/spec/maxReplicas", 0), intDefault(item, "/status/currentReplicas", 0)
	desired := intDefault(item, "/status/desiredReplicas", current)
	targets := []string{}
	currents := arrAt(item, "/status/currentMetrics")
	metricValue := func(v any, stage string, fallback string) string {
		if n := intAt(v, "/resource/"+stage+"/averageUtilization"); n != nil {
			return fmt.Sprintf("%d%%", *n)
		}
		return stringOr(firstString(v, "/resource/"+stage+"/averageValue", "/pods/"+stage+"/averageValue", "/external/"+stage+"/averageValue", "/external/"+stage+"/value", "/object/"+stage+"/value"), fallback)
	}
	for i, m := range arrAt(item, "/spec/metrics") {
		name := stringOr(firstString(m, "/resource/name", "/pods/metric/name", "/external/metric/name", "/object/metric/name"), "metric")
		cur := "<unknown>"
		if i < len(currents) {
			cur = metricValue(currents[i], "current", cur)
		}
		targets = append(targets, name+": "+cur+"/"+metricValue(m, "target", "?"))
	}
	if len(targets) == 0 {
		if target := intAt(item, "/spec/targetCPUUtilizationPercentage"); target != nil {
			cur := "<unknown>"
			if c := intAt(item, "/status/currentCPUUtilizationPercentage"); c != nil {
				cur = fmt.Sprintf("%d%%", *c)
			}
			targets = append(targets, fmt.Sprintf("cpu: %s/%d%%", cur, *target))
		}
	}
	setRowState(r, fmt.Sprintf("%d/%d", current, max), HealthOK)
	if max > 0 && current >= max {
		r.Health = optional(HealthWarn)
	} else if desired != current {
		r.Health = optional(HealthProgressing)
	}
	r.Ready = optional(r.Status)
	put(r, "reference", strAt(item, "/spec/scaleTargetRef/kind")+"/"+strAt(item, "/spec/scaleTargetRef/name"))
	put(r, "min", min)
	put(r, "max", max)
	put(r, "replicas", current)
	put(r, "desired", desired)
	put(r, "targets", strings.Join(targets, ", "))
}

func NormalizeNode(item any, now chronotime.Time) NodeRow {
	status := "NotReady"
	for _, c := range arrAt(item, "/status/conditions") {
		if strAt(c, "/type") == "Ready" && strAt(c, "/status") == "True" {
			status = "Ready"
			break
		}
	}
	if boolAt(item, "/spec/unschedulable") {
		status += ",SchedulingDisabled"
	}
	labels := stringMap(mapAt(item, "/metadata/labels"))
	roles := []string{}
	for k := range labels {
		if suffix, ok := strings.CutPrefix(k, "node-role.kubernetes.io/"); ok && suffix != "" {
			roles = append(roles, suffix)
		}
	}
	if role, ok := labels["kubernetes.io/role"]; ok && !hasString(roles, role) {
		roles = append(roles, role)
	}
	sort.Strings(roles)
	roleText := "<none>"
	if len(roles) > 0 {
		roleText = strings.Join(roles, ",")
	}
	cpu, mem := int64(0), int64(0)
	if p := ParseCPUMillicores(strAt(item, "/status/capacity/cpu")); p != nil {
		cpu = *p
	}
	if p := ParseMemBytes(strAt(item, "/status/capacity/memory")); p != nil {
		mem = *p
	}
	return NodeRow{Name: strAt(item, "/metadata/name"), Status: status, Roles: roleText, Version: strAt(item, "/status/nodeInfo/kubeletVersion"), CPUCapacity: cpu, MemCapacity: mem, AgeSeconds: age(item, "/metadata/creationTimestamp", now), Labels: labels}
}
func ParsePodMetrics(list any) []PodMetrics {
	out := []PodMetrics{}
	for _, m := range arrAt(list, "/items") {
		pod := PodMetrics{Name: strAt(m, "/metadata/name"), Namespace: strAt(m, "/metadata/namespace"), Containers: []ContainerMetrics{}}
		for _, c := range arrAt(m, "/containers") {
			container := ContainerMetrics{Name: strAt(c, "/name")}
			if p := ParseCPUMillicores(strAt(c, "/usage/cpu")); p != nil {
				container.CPUMillicores = *p
			}
			if p := ParseMemBytes(strAt(c, "/usage/memory")); p != nil {
				container.MemBytes = *p
			}
			pod.Containers = append(pod.Containers, container)
			pod.CPUMillicores += container.CPUMillicores
			pod.MemBytes += container.MemBytes
		}
		out = append(out, pod)
	}
	return out
}
func MergePodMetrics(rows []Row, metrics []PodMetrics) {
	for i := range rows {
		for _, m := range metrics {
			if rows[i].Name == m.Name && rows[i].Namespace == m.Namespace {
				rows[i].CPU = optional(m.CPUMillicores)
				rows[i].Mem = optional(m.MemBytes)
				break
			}
		}
	}
}
func MergeNodeMetrics(rows []NodeRow, list any) {
	for _, m := range arrAt(list, "/items") {
		for i := range rows {
			if rows[i].Name == strAt(m, "/metadata/name") {
				rows[i].CPUUsage = ParseCPUMillicores(strAt(m, "/usage/cpu"))
				rows[i].MemUsage = ParseMemBytes(strAt(m, "/usage/memory"))
				break
			}
		}
	}
}
func PodContainers(pod any) []ContainerRow {
	out := []ContainerRow{}
	for _, g := range []struct {
		spec, status string
		init         bool
	}{{"/spec/initContainers", "/status/initContainerStatuses", true}, {"/spec/containers", "/status/containerStatuses", false}} {
		for _, c := range arrAt(pod, g.spec) {
			name := strAt(c, "/name")
			var st any
			for _, s := range arrAt(pod, g.status) {
				if strAt(s, "/name") == name {
					st = s
					break
				}
			}
			state := "unknown"
			m := mapAt(st, "/state")
			keys := sortedKeys(m)
			if len(keys) > 0 {
				state = keys[0]
				if reason := stringAt(m[keys[0]], "/reason"); reason != nil {
					state += ":" + *reason
				}
			}
			out = append(out, ContainerRow{Name: name, Image: strAt(c, "/image"), Ready: boolAt(st, "/ready"), State: state, Restarts: intDefault(st, "/restartCount", 0), Init: g.init})
		}
	}
	return out
}
func SanitizeManifest(manifest any) any {
	raw, _ := json.Marshal(manifest)
	copy, e := ParseJSON(string(raw))
	if e != nil {
		return nil
	}
	meta := mapAt(copy, "/metadata")
	delete(meta, "managedFields")
	if strAt(copy, "/kind") == "Secret" {
		m := object(copy)
		for _, field := range []string{"data", "stringData"} {
			if data, ok := m[field].(map[string]any); ok {
				for key := range data {
					data[key] = "<redacted>"
				}
			}
		}
		annotations := mapAt(copy, "/metadata/annotations")
		if _, ok := annotations["kubectl.kubernetes.io/last-applied-configuration"]; ok {
			annotations["kubectl.kubernetes.io/last-applied-configuration"] = "<redacted>"
		}
	}
	return copy
}
func ParseEvents(list any) []EventRow {
	out := []EventRow{}
	for _, e := range arrAt(list, "/items") {
		last := firstString(e, "/lastTimestamp", "/eventTime", "/series/lastObservedTime", "/metadata/creationTimestamp")
		count := intAt(e, "/count")
		if count == nil {
			count = intAt(e, "/series/count")
		}
		if count == nil {
			count = optional(int64(1))
		}
		out = append(out, EventRow{Kind: strDefault(e, "/type", "Normal"), Reason: strAt(e, "/reason"), Message: strAt(e, "/message"), Count: *count, LastSeen: last})
	}
	sort.SliceStable(out, func(i, j int) bool { return stringOr(out[i].LastSeen, "") > stringOr(out[j].LastSeen, "") })
	return out
}
func MatchesQuery(row Row, q string) bool {
	q = asciiLower(trim(q))
	if q == "" {
		return true
	}
	hay := func(s string) bool { return strings.Contains(asciiLower(s), q) }
	if hay(row.Name) || hay(row.Namespace) || hay(row.Status) || row.Node != nil && hay(*row.Node) || row.IP != nil && hay(*row.IP) {
		return true
	}
	for _, image := range row.Images {
		if hay(image) {
			return true
		}
	}
	for _, v := range row.Extra {
		if hay(v) {
			return true
		}
	}
	for k, v := range row.Labels {
		if hay(k) || hay(v) {
			return true
		}
	}
	return false
}
