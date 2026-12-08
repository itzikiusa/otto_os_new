package brokers

import (
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/connectionsrepo"
	"otto/internal/serdejson"
)

var schemaBrokerCluster = serdejson.Schema{Name: "BrokerCluster", Fields: []serdejson.Field{
	{Name: "id", Kind: serdejson.String, Required: true},
	{Name: "workspace_id", Kind: serdejson.String, Nullable: true},
	{Name: "name", Kind: serdejson.String, Required: true},
	{Name: "bootstrap_servers", Kind: serdejson.String, Required: true},
	{Name: "security_protocol", Kind: serdejson.Enum, Variants: []string{"plaintext", "ssl", "sasl_plaintext", "sasl_ssl"}, Required: true},
	{Name: "sasl_mechanism", Kind: serdejson.Enum, Nullable: true, Variants: []string{"plain", "scram_sha_256", "scram_sha_512"}},
	{Name: "sasl_username", Kind: serdejson.String, Nullable: true},
	{Name: "has_sasl_password", Kind: serdejson.Bool, Required: true},
	{Name: "tls_skip_verify", Kind: serdejson.Bool, Default: true},
	{Name: "schema_registry_url", Kind: serdejson.String, Nullable: true},
	{Name: "schema_registry_username", Kind: serdejson.String, Nullable: true},
	{Name: "has_sr_password", Kind: serdejson.Bool, Required: true},
	{Name: "metrics_url", Kind: serdejson.String, Nullable: true},
	{Name: "color", Kind: serdejson.String, Nullable: true},
	{Name: "ssh", Kind: serdejson.Struct, Nullable: true, Schema: &schemaTunnelConfig, Default: true},
	{Name: "section_id", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "environment", Kind: serdejson.Enum, Variants: []string{"dev", "staging", "prod"}, Default: true},
	{Name: "read_only", Kind: serdejson.Bool, Default: true},
	{Name: "created_by", Kind: serdejson.String, Required: true},
	{Name: "created_at", Kind: serdejson.String, Validate: validateTime, Required: true},
}}

func (v *BrokerCluster) UnmarshalJSON(b []byte) error {
	f, e := serdejson.Parse(b, schemaBrokerCluster)
	if e != nil {
		return e
	}
	type plain BrokerCluster
	x := plain{SecurityProtocol: Plaintext, Environment: connectionsrepo.Dev}
	normalized, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(normalized, &x); err != nil {
		return err
	}
	*v = BrokerCluster(x)
	return nil
}

var schemaUpsertClusterReq = serdejson.Schema{Name: "UpsertClusterReq", Fields: []serdejson.Field{
	{Name: "name", Kind: serdejson.String, Required: true},
	{Name: "bootstrap_servers", Kind: serdejson.String, Required: true},
	{Name: "security_protocol", Kind: serdejson.Enum, Variants: []string{"plaintext", "ssl", "sasl_plaintext", "sasl_ssl"}, Default: true},
	{Name: "sasl_mechanism", Kind: serdejson.Enum, Nullable: true, Variants: []string{"plain", "scram_sha_256", "scram_sha_512"}, Default: true},
	{Name: "sasl_username", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "sasl_password", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "tls_skip_verify", Kind: serdejson.Bool, Nullable: true, Default: true},
	{Name: "schema_registry_url", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "schema_registry_username", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "schema_registry_password", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "metrics_url", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "color", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "ssh", Kind: serdejson.Struct, Nullable: true, Schema: &schemaTunnelConfig, Default: true},
	{Name: "section_id", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "environment", Kind: serdejson.Enum, Nullable: true, Variants: []string{"dev", "staging", "prod"}, Default: true},
	{Name: "read_only", Kind: serdejson.Bool, Nullable: true, Default: true},
}}

func (v *UpsertClusterReq) UnmarshalJSON(b []byte) error {
	f, e := serdejson.Parse(b, schemaUpsertClusterReq)
	if e != nil {
		return e
	}
	type plain UpsertClusterReq
	x := plain{SecurityProtocol: Plaintext}
	normalized, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(normalized, &x); err != nil {
		return err
	}
	if raw, ok := f["ssh"]; ok {
		var inner *TunnelConfig
		if err = json.Unmarshal(raw, &inner); err != nil {
			return err
		}
		x.SSH = &inner
	}
	if raw, ok := f["section_id"]; ok {
		var inner *string
		if err = json.Unmarshal(raw, &inner); err != nil {
			return err
		}
		x.SectionID = &inner
	}
	*v = UpsertClusterReq(x)
	return nil
}

var schemaBatchStatsReq = serdejson.Schema{Name: "BatchStatsReq", Fields: []serdejson.Field{
	{Name: "names", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}, Required: true},
}}

func (v *BatchStatsReq) UnmarshalJSON(b []byte) error {
	f, e := serdejson.Parse(b, schemaBatchStatsReq)
	if e != nil {
		return e
	}
	type plain BatchStatsReq
	x := plain{}
	normalized, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(normalized, &x); err != nil {
		return err
	}
	*v = BatchStatsReq(x)
	return nil
}

var schemaCreateTopicReq = serdejson.Schema{Name: "CreateTopicReq", Fields: []serdejson.Field{
	{Name: "name", Kind: serdejson.String, Required: true},
	{Name: "partitions", Kind: serdejson.Int32, Default: true},
	{Name: "replication_factor", Kind: serdejson.Int32, Default: true},
	{Name: "configs", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &schemaConfigKV}, Default: true},
	{Name: "confirm", Kind: serdejson.Bool, Default: true},
}}

func (v *CreateTopicReq) UnmarshalJSON(b []byte) error {
	f, e := serdejson.Parse(b, schemaCreateTopicReq)
	if e != nil {
		return e
	}
	type plain CreateTopicReq
	x := plain{Partitions: 1, ReplicationFactor: 1, Configs: []ConfigKV{}}
	normalized, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(normalized, &x); err != nil {
		return err
	}
	*v = CreateTopicReq(x)
	return nil
}

var schemaAlterConfigsReq = serdejson.Schema{Name: "AlterConfigsReq", Fields: []serdejson.Field{
	{Name: "configs", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &schemaConfigKV}, Required: true},
	{Name: "confirm", Kind: serdejson.Bool, Default: true},
}}

func (v *AlterConfigsReq) UnmarshalJSON(b []byte) error {
	f, e := serdejson.Parse(b, schemaAlterConfigsReq)
	if e != nil {
		return e
	}
	type plain AlterConfigsReq
	x := plain{}
	normalized, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(normalized, &x); err != nil {
		return err
	}
	*v = AlterConfigsReq(x)
	return nil
}

var schemaConfigKV = serdejson.Schema{Name: "ConfigKv", Fields: []serdejson.Field{
	{Name: "name", Kind: serdejson.String, Required: true},
	{Name: "value", Kind: serdejson.String, Required: true},
}}

func (v *ConfigKV) UnmarshalJSON(b []byte) error {
	f, e := serdejson.Parse(b, schemaConfigKV)
	if e != nil {
		return e
	}
	type plain ConfigKV
	x := plain{}
	normalized, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(normalized, &x); err != nil {
		return err
	}
	*v = ConfigKV(x)
	return nil
}

var schemaConsumeReq = serdejson.Schema{Name: "ConsumeReq", Fields: []serdejson.Field{
	{Name: "partition", Kind: serdejson.Int32, Nullable: true, Default: true},
	{Name: "start", Kind: serdejson.Value, Validate: validateStartPosition, Default: true},
	{Name: "limit", Kind: serdejson.Usize, Default: true},
	{Name: "max_wait_ms", Kind: serdejson.Uint64, Nullable: true, Default: true},
	{Name: "key_filter", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "value_filter", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "find_from_beginning", Kind: serdejson.Bool, Default: true},
	{Name: "decode", Kind: serdejson.Enum, Variants: []string{"auto", "json", "utf8", "hex", "base64", "protobuf", "avro"}, Default: true},
	{Name: "mask", Kind: serdejson.Bool, Nullable: true, Default: true},
}}

func (v *ConsumeReq) UnmarshalJSON(b []byte) error {
	f, e := serdejson.Parse(b, schemaConsumeReq)
	if e != nil {
		return e
	}
	type plain ConsumeReq
	x := plain{Start: StartPosition{Type: "latest"}, Limit: 50, Decode: Auto}
	normalized, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(normalized, &x); err != nil {
		return err
	}
	*v = ConsumeReq(x)
	return nil
}

var schemaPartitionStart = serdejson.Schema{Name: "PartitionStart", Fields: []serdejson.Field{
	{Name: "partition", Kind: serdejson.Int32, Required: true},
	{Name: "offset", Kind: serdejson.Int64, Required: true},
}}

func (v *PartitionStart) UnmarshalJSON(b []byte) error {
	f, e := serdejson.Parse(b, schemaPartitionStart)
	if e != nil {
		return e
	}
	type plain PartitionStart
	x := plain{}
	normalized, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(normalized, &x); err != nil {
		return err
	}
	*v = PartitionStart(x)
	return nil
}

var schemaConsumeOpts = serdejson.Schema{Name: "ConsumeOpts", Fields: []serdejson.Field{
	{Name: "preview", Kind: serdejson.Bool, Default: true},
	{Name: "start_offsets", Kind: serdejson.Array, Nullable: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &schemaPartitionStart}, Default: true},
	{Name: "exact_offsets", Kind: serdejson.Array, Nullable: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &schemaPartitionStart}, Default: true},
}}

func (v *ConsumeOpts) UnmarshalJSON(b []byte) error {
	f, e := serdejson.Parse(b, schemaConsumeOpts)
	if e != nil {
		return e
	}
	type plain ConsumeOpts
	x := plain{}
	normalized, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(normalized, &x); err != nil {
		return err
	}
	*v = ConsumeOpts(x)
	return nil
}

var schemaMessageHeader = serdejson.Schema{Name: "MessageHeader", Fields: []serdejson.Field{
	{Name: "key", Kind: serdejson.String, Required: true},
	{Name: "value", Kind: serdejson.String, Required: true},
}}

func (v *MessageHeader) UnmarshalJSON(b []byte) error {
	f, e := serdejson.Parse(b, schemaMessageHeader)
	if e != nil {
		return e
	}
	type plain MessageHeader
	x := plain{}
	normalized, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(normalized, &x); err != nil {
		return err
	}
	*v = MessageHeader(x)
	return nil
}

var schemaProduceReq = serdejson.Schema{Name: "ProduceReq", Fields: []serdejson.Field{
	{Name: "partition", Kind: serdejson.Int32, Nullable: true, Default: true},
	{Name: "key", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "value", Kind: serdejson.String, Required: true},
	{Name: "headers", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &schemaMessageHeader}, Default: true},
	{Name: "key_base64", Kind: serdejson.Bool, Default: true},
	{Name: "value_base64", Kind: serdejson.Bool, Default: true},
	{Name: "confirm", Kind: serdejson.Bool, Default: true},
}}

func (v *ProduceReq) UnmarshalJSON(b []byte) error {
	f, e := serdejson.Parse(b, schemaProduceReq)
	if e != nil {
		return e
	}
	type plain ProduceReq
	x := plain{Headers: []MessageHeader{}}
	normalized, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(normalized, &x); err != nil {
		return err
	}
	*v = ProduceReq(x)
	return nil
}

var schemaCompatCheckReq = serdejson.Schema{Name: "CompatCheckReq", Fields: []serdejson.Field{
	{Name: "schema", Kind: serdejson.String, Required: true},
	{Name: "schema_type", Kind: serdejson.String, Nullable: true, Default: true},
}}

func (v *CompatCheckReq) UnmarshalJSON(b []byte) error {
	f, e := serdejson.Parse(b, schemaCompatCheckReq)
	if e != nil {
		return e
	}
	type plain CompatCheckReq
	x := plain{}
	normalized, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(normalized, &x); err != nil {
		return err
	}
	*v = CompatCheckReq(x)
	return nil
}

var schemaReplayTransform = serdejson.Schema{Name: "ReplayTransform", Fields: []serdejson.Field{
	{Name: "set_key", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "add_header", Kind: serdejson.Value, Nullable: true, Validate: validateHeaderPair, Default: true},
}}

func (v *ReplayTransform) UnmarshalJSON(b []byte) error {
	f, e := serdejson.Parse(b, schemaReplayTransform)
	if e != nil {
		return e
	}
	type plain ReplayTransform
	x := plain{}
	normalized, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(normalized, &x); err != nil {
		return err
	}
	*v = ReplayTransform(x)
	return nil
}

var schemaReplayReq = serdejson.Schema{Name: "ReplayReq", Fields: []serdejson.Field{
	{Name: "source_topic", Kind: serdejson.String, Required: true},
	{Name: "target_topic", Kind: serdejson.String, Required: true},
	{Name: "selector", Kind: serdejson.Value, Validate: validateReplaySelector, Required: true},
	{Name: "transform", Kind: serdejson.Struct, Nullable: true, Schema: &schemaReplayTransform, Default: true},
	{Name: "confirm", Kind: serdejson.Bool, Default: true},
}}

func (v *ReplayReq) UnmarshalJSON(b []byte) error {
	f, e := serdejson.Parse(b, schemaReplayReq)
	if e != nil {
		return e
	}
	type plain ReplayReq
	x := plain{}
	normalized, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(normalized, &x); err != nil {
		return err
	}
	*v = ReplayReq(x)
	return nil
}

var schemaNewLagAlertReq = serdejson.Schema{Name: "NewLagAlertReq", Fields: []serdejson.Field{
	{Name: "topic", Kind: serdejson.String, Required: true},
	{Name: "group_name", Kind: serdejson.String, Required: true},
	{Name: "threshold", Kind: serdejson.Int64, Required: true},
}}

func (v *NewLagAlertReq) UnmarshalJSON(b []byte) error {
	f, e := serdejson.Parse(b, schemaNewLagAlertReq)
	if e != nil {
		return e
	}
	type plain NewLagAlertReq
	x := plain{}
	normalized, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(normalized, &x); err != nil {
		return err
	}
	*v = NewLagAlertReq(x)
	return nil
}
func validateTime(b json.RawMessage) error { var t chronotime.Time; return json.Unmarshal(b, &t) }
