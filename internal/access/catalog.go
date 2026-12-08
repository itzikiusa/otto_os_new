// Package access implements separate feature, workspace and resource axes.
// An allow here never widens an authenticated token's independent ceiling.
package access

import (
	"encoding/json"
	"fmt"
	"otto/internal/auth"
	"otto/internal/serdejson"
)

type Capability uint8

const (
	None Capability = iota
	View
	Edit
	Admin
)

func (c Capability) String() string {
	switch c {
	case None:
		return "none"
	case View:
		return "view"
	case Edit:
		return "edit"
	case Admin:
		return "admin"
	}
	return ""
}
func ParseCapability(s string) (Capability, bool) {
	switch s {
	case "none":
		return None, true
	case "view":
		return View, true
	case "edit":
		return Edit, true
	case "admin":
		return Admin, true
	}
	return None, false
}
func (c Capability) MarshalJSON() ([]byte, error) {
	if c.String() == "" {
		return nil, fmt.Errorf("invalid capability")
	}
	return json.Marshal(c.String())
}
func (c *Capability) UnmarshalJSON(b []byte) error {
	s, e := serdejson.ParseEnum(b, []string{"none", "view", "edit", "admin"})
	if e != nil {
		return e
	}
	v, _ := ParseCapability(s)
	*c = v
	return nil
}

func CapabilityForRole(r auth.Role) Capability {
	switch r {
	case auth.Viewer:
		return View
	case auth.Editor:
		return Edit
	case auth.Admin:
		return Admin
	}
	return None
}

type Feature string

const (
	Agents          Feature = "agents"
	Connections     Feature = "connections"
	Database        Feature = "database"
	Git             Feature = "git"
	Issues          Feature = "issues"
	Product         Feature = "product"
	Swarm           Feature = "swarm"
	ApiClient       Feature = "api_client"
	Workflows       Feature = "workflows"
	Channels        Feature = "channels"
	SkillEval       Feature = "skill_eval"
	Skills          Feature = "skills"
	Insights        Feature = "insights"
	Usage           Feature = "usage"
	SelfImprovement Feature = "self_improvement"
	Context         Feature = "context"
	Settings        Feature = "settings"
	Users           Feature = "users"
	Canvas          Feature = "canvas"
	Design          Feature = "design"
	ProofPack       Feature = "proof_pack"
	Mcp             Feature = "mcp"
	MissionControl  Feature = "mission_control"
	ScheduledTasks  Feature = "scheduled_tasks"
	RunWithOtto     Feature = "run_with_otto"
	Browser         Feature = "browser"
	Aws             Feature = "aws"
	AwsS3           Feature = "aws_s3"
	AwsSqs          Feature = "aws_sqs"
	AwsEc2          Feature = "aws_ec2"
	AwsAthena       Feature = "aws_athena"
	AwsEks          Feature = "aws_eks"
	AwsRds          Feature = "aws_rds"
	Kubernetes      Feature = "kubernetes"
	Containers      Feature = "containers"
	Ci              Feature = "ci"
)

func (f Feature) String() string { return string(f) }
func Features() []Feature {
	return []Feature{Agents, Connections, Database, Git, Issues, Product, Swarm, ApiClient, Workflows, Channels, SkillEval, Skills, Insights, Usage, SelfImprovement, Context, Settings, Users, Canvas, Design, ProofPack, Mcp, MissionControl, ScheduledTasks, RunWithOtto, Browser, Aws, AwsS3, AwsSqs, AwsEc2, AwsAthena, AwsEks, AwsRds, Kubernetes, Containers, Ci}
}
func ParseFeature(s string) (Feature, bool) {
	if s == "jenkins" {
		return Ci, true
	}
	for _, f := range Features() {
		if f.String() == s {
			return f, true
		}
	}
	return "", false
}
func (f *Feature) UnmarshalJSON(b []byte) error {
	names := make([]string, 0, len(Features())+1)
	names = append(names, "jenkins")
	for _, v := range Features() {
		names = append(names, string(v))
	}
	v, e := serdejson.ParseEnum(b, names)
	if e != nil {
		return e
	}
	*f, _ = ParseFeature(v)
	return nil
}
