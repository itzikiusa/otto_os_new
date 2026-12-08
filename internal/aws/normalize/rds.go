package normalize

import (
	"encoding/json"

	"otto/internal/core"
)

type RDSInstance struct {
	Identifier         string            `json:"identifier"`
	Engine             *string           `json:"engine"`
	EngineVersion      *string           `json:"engine_version"`
	Class              *string           `json:"class"`
	Status             string            `json:"status"`
	AZ                 *string           `json:"az"`
	MultiAZ            bool              `json:"multi_az"`
	StorageGB          *uint64           `json:"storage_gb"`
	StorageType        *string           `json:"storage_type"`
	Endpoint           *string           `json:"endpoint"`
	Port               *uint16           `json:"port"`
	DBName             *string           `json:"db_name"`
	MasterUsername     *string           `json:"master_username"`
	PubliclyAccessible bool              `json:"publicly_accessible"`
	Created            *string           `json:"created"`
	Tags               map[string]string `json:"tags"`
}
type RDSInstancesResp struct {
	Instances []RDSInstance `json:"instances"`
}
type RDSDetail struct {
	RDSInstance
	Raw any `json:"raw"`
}
type RDSQuery struct {
	Region *string `json:"region"`
	Q      *string `json:"q"`
}

func NormalizeRDSInstance(v any) *RDSInstance {
	id := awsStringField(v, "DBInstanceIdentifier")
	if id == nil {
		return nil
	}
	ep := awsValueField(v, "Endpoint")
	var port *uint16
	if n := awsU64(awsValueField(ep, "Port")); n != nil && *n <= 65535 {
		p := uint16(*n)
		port = &p
	}
	multi, _ := awsValueField(v, "MultiAZ").(bool)
	public, _ := awsValueField(v, "PubliclyAccessible").(bool)
	return &RDSInstance{Identifier: *id, Engine: awsStringField(v, "Engine"), EngineVersion: awsStringField(v, "EngineVersion"), Class: awsStringField(v, "DBInstanceClass"), Status: awsDefault(awsStringField(v, "DBInstanceStatus"), "unknown"), AZ: awsStringField(v, "AvailabilityZone"), MultiAZ: multi, StorageGB: awsU64(awsValueField(v, "AllocatedStorage")), StorageType: awsStringField(v, "StorageType"), Endpoint: awsStringField(ep, "Address"), Port: port, DBName: awsStringField(v, "DBName"), MasterUsername: awsStringField(v, "MasterUsername"), PubliclyAccessible: public, Created: awsStringField(v, "InstanceCreateTime"), Tags: awsTagMap(awsValueField(v, "TagList"))}
}
func NormalizeRDSInstances(v any) []RDSInstance {
	out := []RDSInstance{}
	for _, item := range awsArray(awsValueField(v, "DBInstances")) {
		if row := NormalizeRDSInstance(item); row != nil {
			out = append(out, *row)
		}
	}
	return out
}
func RDSMatchesQuery(i RDSInstance, q string) bool {
	return awsMatches(q, &i.Identifier, i.Engine, i.Class, i.Endpoint, i.DBName)
}
func ValidateRDSIdentifier(id string) error {
	valid := len(id) > 0 && len(id) <= 63
	if valid {
		valid = awsASCIILetter(id[0])
		for i := 0; i < len(id); i++ {
			c := id[i]
			if !awsASCIILetter(c) && !awsASCIIDigit(c) && c != '-' {
				valid = false
				break
			}
		}
	}
	if !valid {
		return core.Error{Kind: core.Invalid, Detail: "invalid DB instance identifier '" + id + "'"}
	}
	return nil
}
func (v RDSInstance) MarshalJSON() ([]byte, error) {
	type wire RDSInstance
	if v.Tags == nil {
		v.Tags = map[string]string{}
	}
	return json.Marshal(wire(v))
}
func (v RDSDetail) MarshalJSON() ([]byte, error) {
	type wire RDSInstance
	if v.Tags == nil {
		v.Tags = map[string]string{}
	}
	return json.Marshal(struct {
		wire
		Raw any `json:"raw"`
	}{wire(v.RDSInstance), v.Raw})
}
func (v RDSInstancesResp) MarshalJSON() ([]byte, error) {
	type wire RDSInstancesResp
	if v.Instances == nil {
		v.Instances = []RDSInstance{}
	}
	return json.Marshal(wire(v))
}
