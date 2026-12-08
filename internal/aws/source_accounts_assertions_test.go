package aws

import (
	"encoding/json"
	"errors"
	"otto/internal/awsenv"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"reflect"
	"strings"
	"testing"
)

func originalAWSEnv(mode awsenv.Mode, profile *string, region string, creds *StaticCreds, endpoint *string) map[string]string {
	m := map[string]string{}
	for _, p := range awsenv.Build(awsenv.Auth{Mode: mode, Profile: profile, Credentials: creds}, region, endpoint) {
		m[p[0]] = p[1]
	}
	return m
}
func originalAWSEnvHas(m map[string]string, key string) bool { _, ok := m[key]; return ok }

// Original source: crates/otto-aws/src/accounts.rs::env_for_profile_mode; source case SHA256 ede145904f2809377786c834b72d15f2457fde7c5db8540b96ca71c4a7b3f5aa.
func TestOriginalAWSCase000(t *testing.T) {
	e := originalAWSEnv(awsenv.Profile, ptr("dev-sso"), "eu-west-1", nil, nil)

	// source-assert: 1
	if e["AWS_PROFILE"] != "dev-sso" {
		t.Fatal("profile environment")
	}

	// source-assert: 2
	if e["AWS_REGION"] != "eu-west-1" {
		t.Fatal("profile environment")
	}

	// source-assert: 3
	if e["AWS_DEFAULT_REGION"] != "eu-west-1" {
		t.Fatal("profile environment")
	}

	// source-assert: 4
	if !originalAWSEnvHas(e, "AWS_PAGER") || e["AWS_PAGER"] != "" {
		t.Fatal("profile environment")
	}

	// source-assert: 5
	if e["AWS_CLI_AUTO_PROMPT"] != "off" {
		t.Fatal("profile environment")
	}

	// source-assert: 6
	if originalAWSEnvHas(e, "AWS_ACCESS_KEY_ID") {
		t.Fatal("unexpected credential environment key")
	}

	// source-assert: 7
	if originalAWSEnvHas(e, "AWS_SECRET_ACCESS_KEY") {
		t.Fatal("unexpected credential environment key")
	}

}

// Original source: crates/otto-aws/src/accounts.rs::env_for_access_keys_mode; source case SHA256 6e6a853c8c4ec07a2ec7b35790e9ef6081463bd3547c545a0f707e4bd34967bf.
func TestOriginalAWSCase001(t *testing.T) {
	creds := &StaticCreds{AccessKeyID: "AKIAIOSFODNN7EXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", SessionToken: ptr("tok")}
	e := originalAWSEnv(awsenv.AccessKeys, nil, "us-west-2", creds, nil)

	// source-assert: 1
	if e["AWS_ACCESS_KEY_ID"] != "AKIAIOSFODNN7EXAMPLE" {
		t.Fatal("static environment")
	}

	// source-assert: 2
	if e["AWS_SECRET_ACCESS_KEY"] != "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY" {
		t.Fatal("static environment")
	}

	// source-assert: 3
	if e["AWS_SESSION_TOKEN"] != "tok" {
		t.Fatal("static environment")
	}

	// source-assert: 4
	if e["AWS_REGION"] != "us-west-2" {
		t.Fatal("static environment")
	}

	// source-assert: 5
	if originalAWSEnvHas(e, "AWS_PROFILE") {
		t.Fatal("profile key in static environment")
	}
	creds.SessionToken = nil
	e = originalAWSEnv(awsenv.AccessKeys, nil, "us-west-2", creds, nil)

	// source-assert: 6
	if originalAWSEnvHas(e, "AWS_SESSION_TOKEN") {
		t.Fatal("unexpected optional static environment key")
	}

	// source-assert: 7
	if originalAWSEnvHas(e, "AWS_ENDPOINT_URL") {
		t.Fatal("unexpected optional static environment key")
	}

	// source-assert: 8
	if originalAWSEnvHas(e, "AWS_EC2_METADATA_DISABLED") {
		t.Fatal("unexpected optional static environment key")
	}

}

// Original source: crates/otto-aws/src/accounts.rs::endpoint_url_is_injected_in_both_auth_modes; source case SHA256 25080a8cdce3cab9c9aeff082feacdb47022b4e1a4b96bc7d7d102f40d17ef77.
func TestOriginalAWSCase002(t *testing.T) {
	e := originalAWSEnv(awsenv.Profile, ptr("p"), "us-east-1", nil, ptr("http://localhost:4566"))

	// source-assert: 1
	if e["AWS_ENDPOINT_URL"] != "http://localhost:4566" {
		t.Fatal("profile endpoint environment")
	}

	// source-assert: 2
	if e["AWS_EC2_METADATA_DISABLED"] != "true" {
		t.Fatal("profile endpoint environment")
	}

	// source-assert: 3
	if e["AWS_PROFILE"] != "p" {
		t.Fatal("profile endpoint environment")
	}
	e = originalAWSEnv(awsenv.AccessKeys, nil, "us-east-1", &StaticCreds{AccessKeyID: "test", SecretAccessKey: "test"}, ptr("http://127.0.0.1:4566"))

	// source-assert: 4
	if e["AWS_ENDPOINT_URL"] != "http://127.0.0.1:4566" {
		t.Fatal("static endpoint environment")
	}

	// source-assert: 5
	if e["AWS_EC2_METADATA_DISABLED"] != "true" {
		t.Fatal("static endpoint environment")
	}

	// source-assert: 6
	if e["AWS_ACCESS_KEY_ID"] != "test" {
		t.Fatal("static endpoint environment")
	}
	e = originalAWSEnv(awsenv.Profile, ptr("p"), "us-east-1", nil, ptr("  "))

	// source-assert: 7
	if originalAWSEnvHas(e, "AWS_ENDPOINT_URL") {
		t.Fatal("blank endpoint emitted")
	}

}

// Original source: crates/otto-aws/src/accounts.rs::endpoint_url_validation; source case SHA256 62ffecb0828c04293fe2062da0554e830bbef7e939092119fd36452d835cd69c.
func TestOriginalAWSCase003(t *testing.T) {
	got1, e1 := ValidateEndpointURL(" http://localhost:4566/ ")

	// source-assert: 1
	if e1 != nil || got1 != "http://localhost:4566" {
		t.Fatal("valid endpoint normalization")
	}
	got2, e2 := ValidateEndpointURL("http://127.0.0.1:4566")

	// source-assert: 2
	if e2 != nil || got2 != "http://127.0.0.1:4566" {
		t.Fatal("valid endpoint normalization")
	}
	got3, e3 := ValidateEndpointURL("http://[::1]:4566")

	// source-assert: 3
	if e3 != nil || got3 != "http://[::1]:4566" {
		t.Fatal("valid endpoint normalization")
	}
	got4, e4 := ValidateEndpointURL("https://vpce-0abc.s3.eu-west-1.vpce.amazonaws.com")

	// source-assert: 4
	if e4 != nil || got4 != "https://vpce-0abc.s3.eu-west-1.vpce.amazonaws.com" {
		t.Fatal("valid endpoint normalization")
	}
	_, e := ValidateEndpointURL("http://minio.internal:9000")
	var typed core.Error

	// source-assert: 5
	if !errors.As(e, &typed) || typed.Kind != core.Invalid || !strings.Contains(typed.Detail, "https") {
		t.Fatal("HTTPS endpoint diagnostic")
	}
	_, e = ValidateEndpointURL("http://10.0.0.5:4566")

	// source-assert: 6
	if e == nil {
		t.Fatal("invalid endpoint")
	}
	_, e = ValidateEndpointURL("ws://localhost:4566")

	// source-assert: 7
	if e == nil {
		t.Fatal("invalid endpoint")
	}
	_, e = ValidateEndpointURL("file:///etc/passwd")

	// source-assert: 8
	if e == nil {
		t.Fatal("invalid endpoint")
	}
	_, e = ValidateEndpointURL("localhost:4566")

	// source-assert: 9
	if e == nil {
		t.Fatal("invalid endpoint")
	}
	_, e = ValidateEndpointURL("http://localhost:4566 --debug")

	// source-assert: 10
	if e == nil {
		t.Fatal("invalid endpoint")
	}
	_, e = ValidateEndpointURL("")

	// source-assert: 11
	if e == nil {
		t.Fatal("invalid endpoint")
	}

}

// Original source: crates/otto-aws/src/accounts.rs::endpoint_url_of_reads_params; source case SHA256 610ed926315594d12dfa9d35a02bb538d16def2b6487083a2a183cfe79dc4de5.
func TestOriginalAWSCase004(t *testing.T) {
	row := AccountRow{ID: "01J", Name: "n", AuthMode: "access_keys", Region: "us-east-1", Params: json.RawMessage(`{"access_key_id":"test","endpoint_url":"http://localhost:4566"}`), Environment: connectionsrepo.Dev, CreatedAt: ct(t, "2020-01-01T00:00:00Z"), UpdatedAt: ct(t, "2020-01-01T00:00:00Z")}

	// source-assert: 1
	if endpointOf(row) == nil || *endpointOf(row) != "http://localhost:4566" {
		t.Fatal("row endpoint")
	}
	dto := AccountFromRow(row)

	// source-assert: 2
	if dto.EndpointURL == nil || *dto.EndpointURL != "http://localhost:4566" {
		t.Fatal("DTO endpoint")
	}
	row.Params = json.RawMessage(`{"access_key_id":"test","endpoint_url":""}`)

	// source-assert: 3
	if endpointOf(row) != nil {
		t.Fatal("empty row endpoint")
	}

	// source-assert: 4
	if AccountFromRow(row).EndpointURL != nil {
		t.Fatal("empty DTO endpoint")
	}

}

// Original source: crates/otto-aws/src/accounts.rs::identity_and_assumed_parse_from_real_shapes; source case SHA256 4e0acd8c2c12830ad427286fb0431d22dc440f18458b2a6f95c146ca80a1b15a.
func TestOriginalAWSCase005(t *testing.T) {
	i := ParseIdentity(originalAWSJSON(t, `{"UserId": "AROAEXAMPLE:otto", "Account": "123456789012", "Arn": "arn:aws:sts::123456789012:assumed-role/Dev/otto"}`))

	// source-assert: 1
	if i == nil || i.Account != "123456789012" {
		t.Fatal("identity account")
	}

	// source-assert: 2
	if i == nil || !strings.HasSuffix(i.ARN, "/otto") {
		t.Fatal("identity ARN")
	}
	c := ParseAssumed(originalAWSJSON(t, `{"Credentials": {"AccessKeyId": "ASIAEXAMPLE", "SecretAccessKey": "s", "SessionToken": "t", "Expiration": "2026-09-02T12:00:00+00:00"}, "AssumedRoleUser": {"AssumedRoleId": "x", "Arn": "y"}}`))

	// source-assert: 3
	if c == nil || c.AccessKeyID != "ASIAEXAMPLE" {
		t.Fatal("assumed access key")
	}

	// source-assert: 4
	if c == nil || c.SessionToken == nil || *c.SessionToken != "t" {
		t.Fatal("assumed token")
	}

	// source-assert: 5
	if ParseAssumed(originalAWSJSON(t, `{}`)) != nil {
		t.Fatal("invalid assumed credential shape")
	}

}

// Original source: crates/otto-aws/src/accounts.rs::probe_classification; source case SHA256 a50eb7a71a908ff5df77ceea524c76e1e19dad92cff75a7d876a3eddaa1212ad.
func TestOriginalAWSCase006(t *testing.T) {
	p, login := ClassifyProbe(CLIOutput{Status: 0, Stderr: ""}, nil)

	// source-assert: 1
	if p != Allowed || login != false {
		t.Fatal("probe classification")
	}
	p, login = ClassifyProbe(CLIOutput{Status: 254, Stderr: "An error occurred (AccessDenied) when calling the ListBuckets operation"}, nil)

	// source-assert: 2
	if p != Denied || login != false {
		t.Fatal("probe classification")
	}
	p, login = ClassifyProbe(CLIOutput{Status: 255, Stderr: "An error occurred (UnauthorizedOperation) when calling DescribeInstances"}, nil)

	// source-assert: 3
	if p != Denied || login != false {
		t.Fatal("probe classification")
	}
	p, login = ClassifyProbe(CLIOutput{Status: 255, Stderr: "Error loading SSO Token: expired"}, nil)

	// source-assert: 4
	if p != Unknown || login != true {
		t.Fatal("probe classification")
	}
	p, login = ClassifyProbe(CLIOutput{Status: 255, Stderr: "Could not connect to the endpoint URL"}, nil)

	// source-assert: 5
	if p != Unknown || login != false {
		t.Fatal("probe classification")
	}
	p, login = ClassifyProbe(CLIOutput{}, core.Error{Kind: core.Upstream, Detail: "timed out"})

	// source-assert: 6
	if p != Unknown || login {
		t.Fatal("failed probe classification")
	}

}

// Original source: crates/otto-aws/src/accounts.rs::json_output_appended_except_for_s3_high_level; source case SHA256 9c45acd59fd4744b5700ab83ece06a61d72ed1d08a5da805fe0f0eebe8d3a6f7.
func TestOriginalAWSCase007(t *testing.T) {

	// source-assert: 1
	if !reflect.DeepEqual(WithJSONOutput([]string{"sqs", "list-queues"}), []string{"sqs", "list-queues", "--output", "json"}) {
		t.Fatal("output argv")
	}

	// source-assert: 2
	if !reflect.DeepEqual(WithJSONOutput([]string{"s3", "cp", "s3://b/k", "-"}), []string{"s3", "cp", "s3://b/k", "-"}) {
		t.Fatal("output argv")
	}

	// source-assert: 3
	if !reflect.DeepEqual(WithJSONOutput([]string{"ec2", "describe-instances", "--output", "json"}), []string{"ec2", "describe-instances", "--output", "json"}) {
		t.Fatal("output argv")
	}

}

// Original source: crates/otto-aws/src/accounts.rs::account_dto_never_carries_secrets; source case SHA256 c5833a1106c30c8a0cf620f6c358ef4129afd3f7702f5429e362fbd6b6b72e99.
func TestOriginalAWSCase008(t *testing.T) {
	ident := json.RawMessage(`{"account":"1","arn":"a","user_id":"u"}`)
	row := AccountRow{ID: "01J", Name: "n", AuthMode: "access_keys", Region: "us-east-1", Params: json.RawMessage(`{"access_key_id":"AKIAX","color":"#0f0"}`), SecretRef: ptr("aws-01J"), Identity: &ident, Environment: connectionsrepo.Dev, CreatedAt: ct(t, "2020-01-01T00:00:00Z"), UpdatedAt: ct(t, "2020-01-01T00:00:00Z")}
	v := originalAWSWire(t, AccountFromRow(row))

	// source-assert: 1
	if v["auth_mode"] != "access_keys" {
		t.Fatal("public DTO field")
	}

	// source-assert: 2
	if v["access_key_id"] != "AKIAX" {
		t.Fatal("public DTO field")
	}

	// source-assert: 3
	if v["color"] != "#0f0" {
		t.Fatal("public DTO field")
	}

	// source-assert: 4
	if v["identity"].(map[string]any)["account"] != "1" {
		t.Fatal("cached identity")
	}
	_, hasSecretRef := v["secret_ref"]
	_, hasSecret := v["secret_access_key"]

	// source-assert: 5
	if hasSecretRef {
		t.Fatal("opaque reference exposed")
	}

	// source-assert: 6
	if hasSecret {
		t.Fatal("secret exposed")
	}

}
