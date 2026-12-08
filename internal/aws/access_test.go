package aws

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
)

func TestSourceAWSBucketPolicyAndSetupAuthority(t *testing.T) {
	children := []string{"bucket:alpha"}
	policy := access.AccessPolicy{Kind: access.AWSAccount, ResourceID: "a", Mode: access.Enforced, Revision: 1, Rules: []access.AccessRule{{ID: "rule", SubjectKind: access.SubjectUser, SubjectID: "u", Effect: access.Allow, Operations: []string{"discover", "s3_read"}, Children: &children, GrantableOperations: []string{}}}}
	if e := ValidatePolicy(policy); e != nil {
		t.Fatal(e)
	}
	for _, child := range []string{"other:alpha", "bucket:", "bucket:UPPER", "bucket:" + strings.Repeat("a", 64)} {
		bad := policy
		rule := policy.Rules[0]
		values := []string{child}
		rule.Children = &values
		bad.Rules = []access.AccessRule{rule}
		if e := ValidatePolicy(bad); e == nil {
			t.Fatal("invalid AWS scope accepted", child)
		}
	}
	policy.Rules[0].Operations = []string{"discover", "ec2_view"}
	if e := ValidatePolicy(policy); e == nil || !strings.Contains(e.Error(), "only S3 object operations") {
		t.Fatal(e)
	}
	root := identity.User{ID: "root", IsRoot: true}
	if e := RequireSetupAuthority(context.Background(), root); e != nil {
		t.Fatal(e)
	}
	withheld := auth.WithRequestCredential(context.Background(), auth.RequestCredential{Agent: true, RootWithheld: true})
	if e := RequireSetupAuthority(withheld, root); e == nil || e.Error() != auth.RootRefusal(withheld).Error() {
		t.Fatal(e)
	}
	for _, user := range []identity.User{{ID: "ordinary"}, {ID: "disabled-root", IsRoot: true, Disabled: true}} {
		if e := RequireSetupAuthority(context.Background(), user); e == nil {
			t.Fatal("untrusted credential setup accepted")
		}
	}
}
func TestSourceAWSResourceCheckHidesAccountsAndScopesBuckets(t *testing.T) {
	r, store := accountStore(t)
	ctx := context.Background()
	root, e := identity.New(store).Create(ctx, "root", "x", "root", true)
	if e != nil {
		t.Fatal(e)
	}
	user, e := identity.New(store).Create(ctx, "reader", "x", "reader", false)
	if e != nil {
		t.Fatal(e)
	}
	a, e := r.Create(ctx, NewAccount{Name: "private", AuthMode: "profile", Region: "us-east-1", Params: []byte(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	if e := InitializeAccess(ctx, store, root, a.ID); e != nil {
		t.Fatal(e)
	}
	if e := CheckAccount(ctx, store, user, a.ID, "s3_read", ptr("alpha")); e == nil {
		t.Fatal("unlisted account exposed")
	} else {
		var typed core.Error
		if !errors.As(e, &typed) || typed.Kind != core.NotFound || typed.Detail != "AWS account" {
			t.Fatal(e)
		}
	}
	if e := store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("INSERT INTO user_feature_grants(user_id,feature,capability) VALUES(?,?,?)", user.ID, "aws", "view")
		return e
	}); e != nil {
		t.Fatal(e)
	}
	repo := access.NewResourceAccessRepo(store)
	policy, e := repo.GetPolicy(ctx, access.AWSAccount, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	children := []string{"bucket:alpha"}
	policy.Rules = append(policy.Rules, access.AccessRule{ID: "bucket-reader", SubjectKind: access.SubjectUser, SubjectID: user.ID, Effect: access.Allow, Operations: []string{"discover", "s3_read"}, Children: &children, GrantableOperations: []string{}})
	if _, e := repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: root.ID}); e != nil {
		t.Fatal(e)
	}
	if e := CheckAccount(ctx, store, user, a.ID, "s3_read", ptr("alpha")); e != nil {
		t.Fatal(e)
	}
	if e := CheckAccount(ctx, store, user, a.ID, "s3_read", ptr("beta")); e == nil || !strings.Contains(e.Error(), "AWS account does not allow s3_read") {
		t.Fatal(e)
	}
	if ok, e := CanConfigure(ctx, store, user, a.ID); e != nil || ok {
		t.Fatal("bucket reader can configure", ok, e)
	}
}
