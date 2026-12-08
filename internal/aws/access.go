package aws

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
)

func ValidatePolicy(policy access.AccessPolicy) error {
	if e := access.ValidatePolicy(policy); e != nil {
		return e
	}
	for _, rule := range policy.Rules {
		if rule.Children == nil {
			continue
		}
		for _, child := range *rule.Children {
			name, ok := strings.CutPrefix(child, "bucket:")
			if !ok {
				return core.Error{Kind: core.Invalid, Detail: "AWS child scopes must be bucket:<name>"}
			}
			if len(name) == 0 || len(name) > 63 {
				return core.Error{Kind: core.Invalid, Detail: "invalid bucket scope"}
			}
			for _, c := range name {
				if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.') {
					return core.Error{Kind: core.Invalid, Detail: "invalid bucket scope"}
				}
			}
		}
		for _, op := range append(append([]string{}, rule.Operations...), rule.GrantableOperations...) {
			switch op {
			case "discover", "s3_list", "s3_read", "s3_write", "s3_delete":
			default:
				return core.Error{Kind: core.Invalid, Detail: "only S3 object operations support bucket scopes"}
			}
		}
	}
	return nil
}
func AccessAllowed(ctx context.Context, store *state.Store, user identity.User, id, operation string, bucket *string) (bool, error) {
	cap, e := access.NewGrantsRepo(store).CapabilityOf(ctx, user, access.Aws)
	if e != nil {
		return false, e
	}
	if cap < access.View {
		return false, nil
	}
	var child *string
	if bucket != nil {
		v := "bucket:" + *bucket
		child = &v
	}
	d, e := access.NewResourceAccess(store).Evaluate(ctx, user, access.ResourceRef{Kind: access.AWSAccount, ID: id, Child: child}, operation)
	if e != nil {
		var typed core.Error
		if errors.As(e, &typed) && typed.Kind == core.NotFound {
			return false, nil
		}
		return false, e
	}
	return d.Allowed, nil
}
func CheckAccount(ctx context.Context, store *state.Store, user identity.User, id, operation string, bucket *string) error {
	visible, e := AccessAllowed(ctx, store, user, id, "discover", nil)
	if e != nil {
		return e
	}
	if !visible {
		return core.Error{Kind: core.NotFound, Detail: "AWS account"}
	}
	ok, e := AccessAllowed(ctx, store, user, id, operation, bucket)
	if e != nil {
		return e
	}
	if !ok {
		return core.Error{Kind: core.Forbidden, Detail: fmt.Sprintf("AWS account does not allow %s", operation)}
	}
	return nil
}
// A typed confirmation is asserted by the client. Request credential provenance
// decides whether the caller can supply it.
func refuseAgentConfirmation(ctx context.Context, what string) error {
	if auth.RequestIsAgent(ctx) {
		return core.Error{Kind: core.Forbidden, Detail: fmt.Sprintf("an agent session's credential cannot confirm %s — a person signed in to Otto must run it", what)}
	}
	return nil
}

func RequireSetupAuthority(ctx context.Context, user identity.User) error {
	if auth.RootAuthority(ctx, user) && !user.Disabled {
		return nil
	}
	if user.IsRoot && !user.Disabled {
		return auth.RootRefusal(ctx)
	}
	return core.Error{Kind: core.Forbidden, Detail: "only root can attach or change native cloud credentials"}
}
func CanConfigure(ctx context.Context, store *state.Store, user identity.User, id string) (bool, error) {
	ok, e := AccessAllowed(ctx, store, user, id, "configure", nil)
	if e != nil || !ok {
		return false, e
	}
	p, e := access.NewResourceAccessRepo(store).GetPolicy(ctx, access.AWSAccount, id)
	if e != nil {
		return false, e
	}
	if p.Mode != access.Legacy {
		return true, nil
	}
	cap, e := access.NewGrantsRepo(store).CapabilityOf(ctx, user, access.Aws)
	return cap >= access.Admin, e
}
func InitializeAccess(ctx context.Context, store *state.Store, user identity.User, id string) error {
	grants := access.NewGrantsRepo(store)
	var operations []string
	for _, op := range access.OperationsFor(access.AWSAccount) {
		feature, need := access.Aws, access.View
		switch op {
		case "discover", "metrics":
			feature, need = access.Aws, access.View
		case "configure", "manage_access":
			feature, need = access.Aws, access.Admin
		case "s3_list", "s3_read":
			feature, need = access.AwsS3, access.View
		case "s3_buckets":
			feature, need = access.AwsS3, access.Admin
		case "s3_write", "s3_delete":
			feature, need = access.AwsS3, access.Edit
		case "ec2_view":
			feature, need = access.AwsEc2, access.View
		case "ec2_start", "ec2_stop", "ec2_reboot", "ec2_terminate":
			feature, need = access.AwsEc2, access.Edit
		case "sqs_view":
			feature, need = access.AwsSqs, access.View
		case "sqs_receive", "sqs_send", "sqs_delete", "sqs_purge", "sqs_redrive":
			feature, need = access.AwsSqs, access.Edit
		case "athena_view":
			feature, need = access.AwsAthena, access.View
		case "athena_query":
			feature, need = access.AwsAthena, access.Edit
		case "eks_view":
			feature, need = access.AwsEks, access.View
		case "eks_import":
			feature, need = access.AwsEks, access.Edit
		case "rds_view":
			feature, need = access.AwsRds, access.View
		default:
			continue
		}
		cap, e := grants.CapabilityOf(ctx, user, feature)
		if e != nil {
			return e
		}
		if cap >= need {
			operations = append(operations, op)
		}
	}
	_, e := access.NewResourceAccessRepo(store).InitializeOwnerPolicy(ctx, access.AWSAccount, id, user.ID, operations, operations, access.AccessActor{RealUserID: user.ID})
	return e
}
