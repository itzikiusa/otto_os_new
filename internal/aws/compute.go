package aws

import (
	"context"
	"fmt"
	"otto/internal/aws/normalize"
	"otto/internal/core"
	"strconv"
	"strings"
	"unicode"
)

func (s *Service) NativeTarget(ctx context.Context, a AccountRow, region *string) (*NativeTarget, error) {
	if s.native.mode == NativeOff {
		return nil, nil
	}
	env, e := s.EnvFor(ctx, a, region)
	if e != nil {
		return nil, e
	}
	return NativeTargetFromEnv(s.native.mode, s.native.endpoint, env), nil
}
func (s *Service) ListEC2(ctx context.Context, a AccountRow, q normalize.EC2Query) (normalize.EC2InstancesResp, error) {
	return s.ListEC2WithProjector(ctx, a, q, nil)
}

func (s *Service) ListEC2WithProjector(ctx context.Context, a AccountRow, q normalize.EC2Query, project EC2ListProjector) (normalize.EC2InstancesResp, error) {
	args := []string{"ec2", "describe-instances"}
	st := trimmed(q.State)
	if st != nil {
		valid := false
		for _, v := range []string{"pending", "running", "shutting-down", "terminated", "stopping", "stopped"} {
			valid = valid || *st == v
		}
		if !valid {
			return normalize.EC2InstancesResp{}, invalid(fmt.Sprintf("unknown instance state '%s'", *st))
		}
		args = append(args, "--filters", "Name=instance-state-name,Values="+*st)
	}
	var instances []normalize.EC2Instance
	nativeOK := false
	target, e := s.NativeTarget(ctx, a, q.Region)
	if e != nil {
		return normalize.EC2InstancesResp{}, e
	}
	if target != nil {
		if project != nil && trimmed(q.Region) != nil {
			instances, e = s.native.projectEC2List(ctx, *target, st, project)
			nativeOK = e == nil
		} else {
			var v any
			v, e = s.native.DescribeInstances(ctx, *target, st, nil)
			nativeOK = e == nil && v != nil
			if nativeOK {
				instances = normalize.NormalizeEC2Instances(v)
			}
		}
		if e != nil && !NativeFallback(e) {
			return normalize.EC2InstancesResp{}, e
		}
		if nativeOK {
			s.touch(ctx, a.ID)
		}
	}
	if !nativeOK {
		v, err := s.RunJSON(ctx, a, q.Region, args)
		if err != nil {
			return normalize.EC2InstancesResp{}, err
		}
		instances = normalize.NormalizeEC2Instances(v)
	}
	if text := trimmed(q.Q); text != nil {
		filtered := instances[:0]
		for _, i := range instances {
			if normalize.EC2MatchesQuery(i, *text) {
				filtered = append(filtered, i)
			}
		}
		instances = filtered
	}
	return normalize.EC2InstancesResp{Instances: instances}, nil
}
func (s *Service) DescribeEC2(ctx context.Context, a AccountRow, id string, region *string) (normalize.EC2Detail, error) {
	if e := normalize.ValidateInstanceID(id); e != nil {
		return normalize.EC2Detail{}, e
	}
	v, e := s.RunJSON(ctx, a, region, []string{"ec2", "describe-instances", "--instance-ids", id})
	if e != nil {
		return normalize.EC2Detail{}, e
	}
	reservations := array(mapField(v, "Reservations"))
	if len(reservations) == 0 {
		return normalize.EC2Detail{}, core.Error{Kind: core.NotFound, Detail: "instance " + id}
	}
	instances := array(mapField(reservations[0], "Instances"))
	if len(instances) == 0 {
		return normalize.EC2Detail{}, core.Error{Kind: core.NotFound, Detail: "instance " + id}
	}
	raw := instances[0]
	i := normalize.NormalizeEC2Instance(raw)
	if i == nil {
		return normalize.EC2Detail{}, core.Error{Kind: core.Upstream, Detail: "describe-instances: malformed instance"}
	}
	return normalize.EC2Detail{EC2Instance: *i, Raw: raw}, nil
}
func (s *Service) PowerEC2(ctx context.Context, a AccountRow, id string, action normalize.PowerAction, confirm, region *string) (normalize.StateChangeResp, error) {
	if e := normalize.ValidateInstanceID(id); e != nil {
		return normalize.StateChangeResp{}, e
	}
	if action == normalize.PowerStop || action == normalize.PowerReboot {
		if confirm == nil || *confirm != id {
			return normalize.StateChangeResp{}, invalid(fmt.Sprintf("confirm_id must equal the instance id '%s'", id))
		}
		if e := refuseAgentConfirmation(ctx, fmt.Sprintf("%s of instance %s", action, id)); e != nil {
			return normalize.StateChangeResp{}, e
		}
	}
	if action == normalize.PowerReboot {
		before, e := s.DescribeEC2(ctx, a, id, region)
		if e != nil {
			return normalize.StateChangeResp{}, e
		}
		if _, e = s.Run(ctx, a, region, []string{"ec2", "reboot-instances", "--instance-ids", id}); e != nil {
			return normalize.StateChangeResp{}, e
		}
		return normalize.StateChangeResp{PreviousState: before.State, CurrentState: before.State}, nil
	}
	op, key := "start-instances", "StartingInstances"
	switch action {
	case normalize.PowerStart:
	case normalize.PowerStop:
		op, key = "stop-instances", "StoppingInstances"
	default:
		return normalize.StateChangeResp{}, invalid("unknown power action")
	}
	v, e := s.RunJSON(ctx, a, region, []string{"ec2", op, "--instance-ids", id})
	if e != nil {
		return normalize.StateChangeResp{}, e
	}
	change := normalize.NormalizeStateChange(v, key)
	if change == nil {
		return normalize.StateChangeResp{}, core.Error{Kind: core.Upstream, Detail: op + " returned no state change"}
	}
	return *change, nil
}
func (s *Service) ListRDS(ctx context.Context, a AccountRow, q normalize.RDSQuery) (normalize.RDSInstancesResp, error) {
	v, e := s.RunJSON(ctx, a, q.Region, []string{"rds", "describe-db-instances"})
	if e != nil {
		return normalize.RDSInstancesResp{}, e
	}
	instances := normalize.NormalizeRDSInstances(v)
	if text := trimmed(q.Q); text != nil {
		filtered := instances[:0]
		for _, i := range instances {
			if normalize.RDSMatchesQuery(i, *text) {
				filtered = append(filtered, i)
			}
		}
		instances = filtered
	}
	return normalize.RDSInstancesResp{Instances: instances}, nil
}
func (s *Service) DescribeRDS(ctx context.Context, a AccountRow, id string, region *string) (normalize.RDSDetail, error) {
	if e := normalize.ValidateRDSIdentifier(id); e != nil {
		return normalize.RDSDetail{}, e
	}
	v, e := s.RunJSON(ctx, a, region, []string{"rds", "describe-db-instances", "--db-instance-identifier", id})
	if e != nil {
		return normalize.RDSDetail{}, e
	}
	instances := array(mapField(v, "DBInstances"))
	if len(instances) == 0 {
		return normalize.RDSDetail{}, core.Error{Kind: core.NotFound, Detail: "db instance " + id}
	}
	raw := instances[0]
	i := normalize.NormalizeRDSInstance(raw)
	if i == nil {
		return normalize.RDSDetail{}, core.Error{Kind: core.Upstream, Detail: "describe-db-instances: malformed instance"}
	}
	return normalize.RDSDetail{RDSInstance: *i, Raw: raw}, nil
}

const EKSDescribeCap = 20

func (s *Service) ListEKS(ctx context.Context, a AccountRow, region *string) (normalize.EKSClustersResp, error) {
	v, e := s.RunJSON(ctx, a, region, []string{"eks", "list-clusters"})
	if e != nil {
		return normalize.EKSClustersResp{}, e
	}
	names := normalize.ClusterNames(v)
	clusters := s.describeEKSNames(ctx, a, region, names[:min(len(names), EKSDescribeCap)])
	return normalize.EKSClustersResp{Clusters: clusters}, nil
}

func (s *Service) ListEKSPaged(ctx context.Context, a AccountRow, q normalize.EKSClustersQuery) (normalize.EKSClustersResp, error) {
	maxItems := uint32(100)
	if q.Max != nil {
		maxItems = min(max(*q.Max, 1), 100)
	}
	args := []string{"eks", "list-clusters", "--max-items", strconv.FormatUint(uint64(maxItems), 10)}
	if q.Token != nil && *q.Token != "" {
		// Preserve the signed CLI parameter-expansion refusal without altering the token.
		prefix := strings.ToLower(strings.TrimLeftFunc(*q.Token, unicode.IsSpace))
		if strings.HasPrefix(prefix, "file://") || strings.HasPrefix(prefix, "fileb://") ||
			strings.HasPrefix(prefix, "http://") || strings.HasPrefix(prefix, "https://") {
			return normalize.EKSClustersResp{}, invalid("token must not start with file://, fileb://, http://, or https://")
		}
		// The Go EKS list has no native transport to resume this cursor.
		if _, native := NativeToken(*q.Token); native {
			return normalize.EKSClustersResp{}, ForeignTokenError()
		}
		args = append(args, "--starting-token="+*q.Token)
	}
	v, e := s.RunJSON(ctx, a, q.Region, args)
	if e != nil {
		return normalize.EKSClustersResp{}, e
	}
	next := stringPtr(v, "nextToken")
	if next == nil {
		next = stringPtr(v, "NextToken")
	}
	if next != nil && *next == "" {
		next = nil
	}
	names := normalize.ClusterNames(v)
	enriched := min(len(names), EKSDescribeCap)
	clusters := s.describeEKSNames(ctx, a, q.Region, names[:enriched])
	for _, name := range names[enriched:] {
		clusters = append(clusters, normalize.EKSCluster{Name: name, Status: "UNKNOWN", DetailsPending: true})
	}
	return normalize.EKSClustersResp{Clusters: clusters, NextToken: next, Truncated: next != nil}, nil
}

func (s *Service) describeEKSNames(ctx context.Context, a AccountRow, region *string, names []string) []normalize.EKSCluster {
	clusters := make([]normalize.EKSCluster, 0, len(names))
	for _, name := range names {
		v, e := s.RunJSON(ctx, a, region, []string{"eks", "describe-cluster", "--name", name})
		if e != nil {
			clusters = append(clusters, normalize.EKSCluster{Name: name, Status: "UNKNOWN"})
			continue
		}
		if c := normalize.NormalizeEKSCluster(v); c != nil {
			clusters = append(clusters, *c)
		}
	}
	return clusters
}

func (s *Service) DescribeEKS(ctx context.Context, a AccountRow, name string, region *string) (normalize.ClusterDetail, error) {
	if e := normalize.ValidateClusterName(name); e != nil {
		return normalize.ClusterDetail{}, e
	}
	v, e := s.RunJSON(ctx, a, region, []string{"eks", "describe-cluster", "--name", name})
	if e != nil {
		return normalize.ClusterDetail{}, e
	}
	m, _ := v.(map[string]any)
	cluster, ok := m["cluster"]
	if !ok {
		return normalize.ClusterDetail{}, core.Error{Kind: core.NotFound, Detail: "eks cluster " + name}
	}
	ng, e := s.RunJSON(ctx, a, region, []string{"eks", "list-nodegroups", "--cluster-name", name})
	if e != nil {
		return normalize.ClusterDetail{}, e
	}
	names := []string{}
	for _, v := range array(mapField(ng, "nodegroups")) {
		if v, ok := v.(string); ok {
			names = append(names, v)
		}
	}
	if len(names) > EKSDescribeCap {
		names = names[:EKSDescribeCap]
	}
	groups := []normalize.Nodegroup{}
	for _, group := range names {
		v, e := s.RunJSON(ctx, a, region, []string{"eks", "describe-nodegroup", "--cluster-name", name, "--nodegroup-name", group})
		if e == nil {
			if n := normalize.NormalizeNodegroup(v); n != nil {
				groups = append(groups, *n)
			}
		}
	}
	return normalize.ClusterDetail{Cluster: cluster, Nodegroups: groups}, nil
}
