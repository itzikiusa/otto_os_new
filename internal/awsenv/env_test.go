package awsenv

import (
	"reflect"
	"strings"
	"testing"
)

func text(s string) *string { return &s }
func TestSourceProfileAndKeyEnvironmentOrder(t *testing.T) {
	want := [][2]string{{"AWS_REGION", "eu-west-1"}, {"AWS_DEFAULT_REGION", "eu-west-1"}, {"AWS_PAGER", ""}, {"AWS_CLI_AUTO_PROMPT", "off"}, {"AWS_PROFILE", "dev-sso"}}
	if got := Build(Auth{Mode: Profile, Profile: text(" dev-sso ")}, "eu-west-1", nil); !reflect.DeepEqual(got, want) {
		t.Fatal(got, want)
	}
	if got := Build(Auth{Mode: Profile, Profile: text(" ")}, "eu-west-1", nil); !reflect.DeepEqual(got, want[:4]) {
		t.Fatal("blank profile emitted", got)
	}
	got := Build(Auth{Mode: AccessKeys, Credentials: &StaticCreds{"AKIAEXAMPLE", "synthetic", text("tok")}}, "us-east-1", text(" http://localhost:4566 "))
	want = append([][2]string{{"AWS_REGION", "us-east-1"}, {"AWS_DEFAULT_REGION", "us-east-1"}, {"AWS_PAGER", ""}, {"AWS_CLI_AUTO_PROMPT", "off"}, {"AWS_ENDPOINT_URL", "http://localhost:4566"}, {"AWS_EC2_METADATA_DISABLED", "true"}}, [][2]string{{"AWS_ACCESS_KEY_ID", "AKIAEXAMPLE"}, {"AWS_SECRET_ACCESS_KEY", "synthetic"}, {"AWS_SESSION_TOKEN", "tok"}}...)
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got, want)
	}
	got = Build(Auth{Mode: AccessKeys, Credentials: &StaticCreds{SessionToken: text("")}}, "", text(" "))
	if len(got) != 6 {
		t.Fatal("blank optional endpoint/token emitted", got)
	}
}
func TestApplyRemovesOnlyInheritedProfileThenOverlaysLastValue(t *testing.T) {
	inherited := []string{"PATH=/private-fixture", "AWS_PROFILE=daemon", "AWS_REGION=old", "AWS_ACCESS_KEY_ID=inherited", "AWS_PROFILE=other"}
	snapshot := append([]string{}, inherited...)
	got := ApplyInherited(inherited, [][2]string{{"AWS_REGION", "new"}, {"AWS_REGION", "latest"}})
	if !reflect.DeepEqual(snapshot, inherited) {
		t.Fatal("mutated caller environment")
	}
	all := strings.Join(got, "\n")
	if strings.Contains(all, "AWS_PROFILE=") || strings.Contains(all, "AWS_REGION=old") || strings.Contains(all, "AWS_REGION=new\n") {
		t.Fatal(got)
	}
	if !strings.Contains(all, "AWS_REGION=latest") || !strings.Contains(all, "AWS_ACCESS_KEY_ID=inherited") {
		t.Fatal("source only removes AWS_PROFILE", got)
	}
	got = ApplyInherited(inherited, [][2]string{{"AWS_PROFILE", "explicit"}})
	if !strings.Contains(strings.Join(got, "\n"), "AWS_PROFILE=explicit") {
		t.Fatal(got)
	}
}
