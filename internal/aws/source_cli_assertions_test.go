package aws

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/aws/install"
	"otto/internal/core"
	"strings"
	"testing"
)

// Original source: crates/otto-aws/src/cli.rs::classifies_expired_vs_denied_vs_other; source case SHA256 f48bd67d01886ac93a9326326de46697fd8ca0f6b7f36cfa9c960709a33ec2a7.
func TestOriginalAWSCase015(t *testing.T) {

	// source-assert: 1
	if ClassifyStderr("Error when retrieving token from sso: Token has expired and refresh failed") != LoginRequired {
		t.Fatal("source full diagnostic classification")
	}

	// source-assert: 2
	if ClassifyStderr("An error occurred (ExpiredTokenException) when calling the GetCallerIdentity operation: The security token included in the request is expired") != LoginRequired {
		t.Fatal("source full diagnostic classification")
	}

	// source-assert: 3
	if ClassifyStderr("Unable to locate credentials. You can configure credentials by running \"aws configure\".") != LoginRequired {
		t.Fatal("source full diagnostic classification")
	}

	// source-assert: 4
	if ClassifyStderr("Error loading SSO Token: Token for https://x.awsapps.com/start does not exist") != LoginRequired {
		t.Fatal("source full diagnostic classification")
	}

	// source-assert: 5
	if ClassifyStderr("An error occurred (AccessDenied) when calling the ListBuckets operation: Access Denied") != AccessDenied {
		t.Fatal("source full diagnostic classification")
	}

	// source-assert: 6
	if ClassifyStderr("An error occurred (UnauthorizedOperation) when calling the DescribeInstances operation: You are not authorized to perform this operation.") != AccessDenied {
		t.Fatal("source full diagnostic classification")
	}

	// source-assert: 7
	if ClassifyStderr("An error occurred (AccessDeniedException) when calling the ListWorkGroups operation") != AccessDenied {
		t.Fatal("source full diagnostic classification")
	}

	// source-assert: 8
	if ClassifyStderr("An error occurred (NoSuchBucket) when calling the ListObjectsV2 operation: The specified bucket does not exist") != Other {
		t.Fatal("source full diagnostic classification")
	}

	// source-assert: 9
	if ClassifyStderr("") != Other {
		t.Fatal("source full diagnostic classification")
	}

}

// Original source: crates/otto-aws/src/cli.rs::error_for_maps_to_contract_variants; source case SHA256 b43d75d4c3305d67dbdb03435c394289d81547bff16c00c2f66ec55296179b35.
func TestOriginalAWSCase016(t *testing.T) {
	mk := func(stderr string) CLIOutput { return CLIOutput{Status: 254, Stderr: stderr, DurationMS: 1} }
	var typed core.Error
	e := ErrorFor(mk("Error loading SSO Token: x\nsecond line"))

	// source-assert: 1
	if !errors.As(e, &typed) || typed.Kind != core.Invalid || !strings.HasPrefix(typed.Detail, "login required: Error loading SSO Token") {
		t.Fatal("login error variant/prefix")
	}
	e = ErrorFor(mk("An error occurred (AccessDenied) when calling X"))
	typed = core.Error{}

	// source-assert: 2
	if !errors.As(e, &typed) || typed.Kind != core.Forbidden {
		t.Fatal("denial variant")
	}
	e = ErrorFor(mk("An error occurred (NoSuchBucket) when calling X"))
	typed = core.Error{}

	// source-assert: 3
	if !errors.As(e, &typed) || typed.Kind != core.Invalid || !strings.Contains(typed.Detail, "NoSuchBucket") {
		t.Fatal("other variant/message")
	}
	e = ErrorFor(mk(""))
	typed = core.Error{}

	// source-assert: 4
	if !errors.As(e, &typed) || typed.Kind != core.Invalid || typed.Detail != "aws exited with status 254" {
		t.Fatal("empty diagnostic fallback")
	}

}

// Original source: crates/otto-aws/src/cli.rs::redacts_aws_key_shapes; source case SHA256 c42c1a8dde9c6dc734b7f09fefd6484954273db2fe9bfb912169e96c76192241.
func TestOriginalAWSCase017(t *testing.T) {
	s := "creds AKIAIOSFODNN7EXAMPLE / wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY --session-token FQoGZXIvYXdzEBYaDDDDDDDD failed"
	r := RedactStderr(s)

	// source-assert: 1
	if strings.Contains(r, "AKIAIOSFODNN7EXAMPLE") {
		t.Fatal("secret shape survived redaction")
	}

	// source-assert: 2
	if strings.Contains(r, "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY") {
		t.Fatal("secret shape survived redaction")
	}

	// source-assert: 3
	if strings.Contains(r, "FQoGZXIvYXdzEBYaDDDDDDDD") {
		t.Fatal("secret shape survived redaction")
	}

	// source-assert: 4
	if !strings.Contains(r, "failed") {
		t.Fatal("ordinary diagnostic text lost")
	}
	plain := "An error occurred (NoSuchBucket) when calling the ListObjectsV2 operation: arn:aws:s3:::my-bucket"

	// source-assert: 5
	if RedactStderr(plain) != plain {
		t.Fatal("nonsecret diagnostic changed")
	}

}

// Original source: crates/otto-aws/src/cli.rs::parse_stdout_handles_empty_and_json; source case SHA256 e82e89dc7be9b5d5c30813182de7884a523a19c28adbbb7d6aba9e3dacf83a27.
func TestOriginalAWSCase018(t *testing.T) {
	v, e := ParseStdout("  \n")
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 1
	if v != nil {
		t.Fatal("empty stdout not null")
	}
	v, e = ParseStdout(`{"a":1}`)
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 2
	if v.(map[string]any)["a"] != json.Number("1") {
		t.Fatal("JSON number")
	}
	_, e = ParseStdout("nope")
	var typed core.Error

	// source-assert: 3
	if !errors.As(e, &typed) || typed.Kind != core.Upstream {
		t.Fatal("invalid stdout variant")
	}

}

// Original source: crates/otto-aws/src/cli.rs::percentile_is_nearest_rank; source case SHA256 faa6e34992090772356963339a9dc42a9008484ec73b819ca8c383885f71499e.
func TestOriginalAWSCase023(t *testing.T) {

	// source-assert: 1
	if percentile(nil, 95) != 0 {
		t.Fatal("empty percentile")
	}

	// source-assert: 2
	if percentile([]uint64{7}, 50) != 7 {
		t.Fatal("singleton percentile")
	}
	v := make([]uint64, 100)
	for i := range v {
		v[i] = uint64(i + 1)
	}

	// source-assert: 3
	if percentile(v, 50) != 50 {
		t.Fatal("nearest rank 50")
	}

	// source-assert: 4
	if percentile(v, 95) != 95 {
		t.Fatal("nearest rank 95")
	}

	// source-assert: 5
	if percentile(v, 100) != 100 {
		t.Fatal("nearest rank 100")
	}

}

// Original source: crates/otto-aws/src/cli.rs::missing_binary_is_not_installed; source case SHA256 6d56951e746d8433d511fd86fd074b5c7f29f4838829b607ee6efdf99c3184a8.
func TestOriginalAWSCase025(t *testing.T) {
	r := NewRunner([]string{"PATH=/usr/bin:/bin"})
	_, e := r.Run(context.Background(), "/definitely/not/aws", nil, nil, DefaultTimeout, nil)
	var typed core.Error

	// source-assert: 1
	if !errors.As(e, &typed) || typed.Kind != core.Invalid || !strings.Contains(typed.Detail, "not installed") {
		t.Fatal("missing executable variant/diagnostic")
	}

}

func TestOriginalAWSCase019(t *testing.T) {
	service, operation := opOf([]string{"s3api", "get-object", "--bucket", "b", "--key", "secret/k"})
	// source-assert: 1
	if service != "s3api" || operation != "get-object" {
		t.Fatal("service/operation labels")
	}
	service, operation = opOf(nil)
	// source-assert: 2
	if service != "" || operation != "" {
		t.Fatal("empty labels")
	}
}

// Source install.rs::parses_v2_and_v1_version_strings.
func TestOriginalAWSCase042(t *testing.T) {
	v := install.ParseVersion("aws-cli/2.17.12 Python/3.11.9 Darwin/24.0.0 exe/x86_64\n")
	// source-assert: 1
	if v == nil || *v != "2.17.12" {
		t.Fatal("v2 version")
	}
	v = install.ParseVersion("aws-cli/1.32.0 Python/3.9.6 Darwin/23.0.0 botocore/1.34.0")
	// source-assert: 2
	if v == nil || *v != "1.32.0" {
		t.Fatal("v1 version")
	}
	// source-assert: 3
	if install.ParseVersion("command not found") != nil {
		t.Fatal("missing version")
	}
}
