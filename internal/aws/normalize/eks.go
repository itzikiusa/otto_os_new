package normalize

import (
	"encoding/json"

	"otto/internal/core"
)

type EKSCluster struct {
	Name           string  `json:"name"`
	Status         string  `json:"status"`
	Version        *string `json:"version"`
	Endpoint       *string `json:"endpoint"`
	ARN            *string `json:"arn"`
	CreatedAt      *string `json:"created_at"`
	DetailsPending bool    `json:"details_pending,omitempty"`
}
type EKSClustersResp struct {
	Clusters  []EKSCluster `json:"clusters"`
	NextToken *string      `json:"next_token,omitempty"`
	Truncated bool         `json:"truncated,omitempty"`
}
type EKSClustersQuery struct {
	Region *string
	Token  *string
	Max    *uint32
}
type Nodegroup struct {
	Name          string   `json:"name"`
	Status        string   `json:"status"`
	Desired       *uint64  `json:"desired"`
	Min           *uint64  `json:"min"`
	Max           *uint64  `json:"max"`
	InstanceTypes []string `json:"instance_types"`
	AMIType       *string  `json:"ami_type"`
}
type ClusterDetail struct {
	Cluster    any         `json:"cluster"`
	Nodegroups []Nodegroup `json:"nodegroups"`
}

func ClusterNames(v any) []string {
	out := []string{}
	for _, value := range awsArray(awsValueField(v, "clusters")) {
		if s := awsString(value); s != nil {
			out = append(out, *s)
		}
	}
	return out
}
func NormalizeEKSCluster(v any) *EKSCluster {
	c := awsValueField(v, "cluster")
	name := awsStringField(c, "name")
	if name == nil {
		return nil
	}
	return &EKSCluster{Name: *name, Status: awsDefault(awsStringField(c, "status"), "UNKNOWN"), Version: awsStringField(c, "version"), Endpoint: awsStringField(c, "endpoint"), ARN: awsStringField(c, "arn"), CreatedAt: awsStringField(c, "createdAt")}
}
func NormalizeNodegroup(v any) *Nodegroup {
	n := awsValueField(v, "nodegroup")
	name := awsStringField(n, "nodegroupName")
	if name == nil {
		return nil
	}
	sc := awsValueField(n, "scalingConfig")
	types := []string{}
	for _, value := range awsArray(awsValueField(n, "instanceTypes")) {
		if s := awsString(value); s != nil {
			types = append(types, *s)
		}
	}
	return &Nodegroup{Name: *name, Status: awsDefault(awsStringField(n, "status"), "UNKNOWN"), Desired: awsU64(awsValueField(sc, "desiredSize")), Min: awsU64(awsValueField(sc, "minSize")), Max: awsU64(awsValueField(sc, "maxSize")), InstanceTypes: types, AMIType: awsStringField(n, "amiType")}
}
func ValidateClusterName(name string) error {
	valid := len(name) > 0 && len(name) <= 100
	if valid {
		for i := 0; i < len(name); i++ {
			c := name[i]
			if !awsASCIILetter(c) && !awsASCIIDigit(c) && c != '-' && c != '_' {
				valid = false
				break
			}
		}
	}
	if !valid {
		return core.Error{Kind: core.Invalid, Detail: "invalid EKS cluster name '" + name + "'"}
	}
	return nil
}
func (v Nodegroup) MarshalJSON() ([]byte, error) {
	type wire Nodegroup
	if v.InstanceTypes == nil {
		v.InstanceTypes = []string{}
	}
	return json.Marshal(wire(v))
}
func (v EKSClustersResp) MarshalJSON() ([]byte, error) {
	type wire EKSClustersResp
	if v.Clusters == nil {
		v.Clusters = []EKSCluster{}
	}
	return json.Marshal(wire(v))
}
func (v ClusterDetail) MarshalJSON() ([]byte, error) {
	type wire ClusterDetail
	if v.Nodegroups == nil {
		v.Nodegroups = []Nodegroup{}
	}
	return json.Marshal(wire(v))
}
