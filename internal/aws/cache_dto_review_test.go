package aws

import (
	"encoding/json"
	"testing"
)

const reviewServices = `{"s3":"denied","sqs":"allowed","ec2":"unknown","athena":"denied","eks":"allowed","S3":"allowed","RDS":"allowed"}`
const reviewStamp = `"2016-12-31T23:59:60.123456789Z"`

func TestReviewCachedDTOExactKeysAndValueDuplicateCollapse(t *testing.T) {
	identity := json.RawMessage(`{"account":"123","arn":"arn","user_id":"u","ACCOUNT":"wrong"}`)
	permissions := json.RawMessage(`{"checked_at":` + reviewStamp + `,"services":` + reviewServices + `,"login_required":false,"LOGIN_REQUIRED":true}`)
	a := AccountFromRow(AccountRow{Identity: &identity, Permissions: &permissions})
	if a.Identity == nil || a.Identity.Account != "123" || a.Permissions == nil || a.Permissions.LoginRequired || a.Permissions.Services.S3 != Denied || a.Permissions.Services.RDS != Unknown {
		t.Fatalf("case-sensitive cache decode failed: identity=%v permissions=%v", a.Identity, a.Permissions)
	}
	p := DecodePermissions(permissions)
	if p == nil || p.LoginRequired || p.Services.S3 != Denied || p.Services.RDS != Unknown || p.CheckedAt.RFC3339() != "2016-12-31T23:59:60.123456789+00:00" {
		t.Fatal(p)
	}
	duplicate := json.RawMessage(`{"checked_at":"not a date","checked_at":` + reviewStamp + `,"services":{"s3":"invalid","s3":"allowed","sqs":"denied","ec2":"unknown","athena":"denied","eks":"allowed"},"login_required":false}`)
	if p := DecodePermissions(duplicate); p == nil || p.Services.S3 != Allowed {
		t.Fatal("cache Value must collapse duplicate keys before typed deserialization", p)
	}
	var direct ServicePerms
	if e := json.Unmarshal([]byte(`{"s3":"denied","s3":"allowed","sqs":"denied","ec2":"unknown","athena":"denied","eks":"allowed"}`), &direct); e == nil {
		t.Fatal("direct typed decoder must retain source duplicate-field rejection")
	}
}

func TestReviewCachedDTOPositionalValuesAndAccountSkipSession(t *testing.T) {
	identity := json.RawMessage(`["123","arn","u"]`)
	permissions := json.RawMessage(`[` + reviewStamp + `,["123","arn","u"],["denied","allowed","unknown","denied","allowed"],false]`)
	a := AccountFromRow(AccountRow{Identity: &identity, Permissions: &permissions})
	if a.Identity == nil || a.Identity.UserID != "u" || a.Permissions == nil || a.Permissions.Identity == nil || a.Permissions.Services.RDS != Unknown {
		t.Fatal("source positional cache values rejected", a.Identity, a.Permissions)
	}
	if p := DecodePermissions(permissions); p == nil || p.Identity == nil || p.Services.S3 != Denied {
		t.Fatal(p)
	}
	var account Account
	object := `{"id":"id","name":"exact","NAME":"wrong","auth_mode":"profile","region":"us-east-1","environment":"dev","created_at":` + reviewStamp + `,"updated_at":` + reviewStamp + `,"SESSION":{"bad":true},"session":"\ud800"}`
	if e := json.Unmarshal([]byte(object), &account); e != nil || account.Name != "exact" || account.Session != nil {
		t.Fatal("source case/skip behavior", account, e)
	}
	sequence := `["id","name","profile",null,"us-east-1",null,null,null,"dev",null,null,null,null,` + reviewStamp + `,` + reviewStamp + `,null]`
	if e := json.Unmarshal([]byte(sequence), &account); e != nil || account.ID != "id" || account.Session != nil || !account.CreatedAt.LeapSecond() {
		t.Fatal("skip_deserializing must not occupy a sequence slot", account, e)
	}
}
