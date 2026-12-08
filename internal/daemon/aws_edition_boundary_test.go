package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/core"
)

func TestAWSConsoleEditionMountedAuthAndSavedAccount(t *testing.T) {
	ctx := context.Background()
	f := integratedAWS(t)
	owner, ownerToken := seedAccount(t, f, "aws-edition-owner", true)
	_, outsiderToken := seedAccount(t, f, "aws-edition-outsider", false)
	viewer, viewerToken := seedAccount(t, f, "aws-edition-viewer", false)
	if err := f.app.grants.SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Aws, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	mcp, err := auth.New(f.store).IssueMCPToken(ctx, owner.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	accountRepo := aws.NewAccountRepo(f.store)
	profile := "isolated-fixture"
	account, err := accountRepo.Create(ctx, aws.NewAccount{
		Name: "Private AWS fixture", AuthMode: string(aws.Profile), Profile: &profile,
		Region: "eu-west-1", Environment: aws.Environment("dev"), CreatedBy: &owner.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := aws.InitializeAccess(ctx, f.store, owner, account.ID); err != nil {
		t.Fatal(err)
	}
	policyRepo := access.NewResourceAccessRepo(f.store)
	policy, err := policyRepo.GetPolicy(ctx, access.AWSAccount, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/aws/accounts/" + account.ID
	verifyDefault := func(h http.Handler) {
		w := call(t, h, "GET", path, "", ownerToken, nil)
		status(t, w, 200)
		body := jsonBody(t, w)
		if body["name"] != account.Name || body["profile"] != profile || strings.Contains(w.Body.String(), "secret_ref") {
			t.Fatalf("ordinary mounted AWS account response: %s", w.Body)
		}
		status(t, call(t, h, "GET", path, "", viewerToken, nil), 404)
	}
	if !builtinAWSConsoleEditionDisabled {
		verifyDefault(f.app.handler)
	}
	f.app.Close()
	options := f.options
	options.DisableBuiltinAWSConsole = true
	neutral, err := newApplication(ctx, f.store, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(neutral.Close)
	if neutral.aws.installer != nil || neutral.aws.service == nil || neutral.transfers == nil {
		t.Fatal("neutral console must exclude its installer and retain the shared transfer owner")
	}
	for _, fixture := range []struct {
		method, path, token string
		status              int
	}{
		{"GET", path, "", 401},
		{"GET", path, outsiderToken, 403},
		{"GET", path, viewerToken, 404},
		{"GET", path, mcp, 403},
		{"POST", "/api/v1/aws/install", viewerToken, 403},
		{"GET", "/api/v1/aws/accounts/%FF", ownerToken, 400},
		{"PUT", "/api/v1/aws/accounts", ownerToken, 405},
		{"GET", "/api/v1/aws/not-a-route", ownerToken, 404},
		{"GET", "/api/v1/health", "", 200},
	} {
		status(t, call(t, neutral.handler, fixture.method, fixture.path, "", fixture.token, nil), fixture.status)
	}
	for _, operation := range []struct{ method, target string }{
		{"GET", path},
		{"PATCH", path},
		{"POST", path + "/eks/clusters/fixture/import-kubeconfig"},
		{"POST", "/api/v1/aws/install"},
	} {
		w := call(t, neutral.handler, operation.method, operation.target, `{"name":"unexpected write"}`, ownerToken, nil)
		status(t, w, http.StatusNotImplemented)
		var problem core.Problem
		if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil || problem.Code != "feature_disabled" || strings.Contains(w.Body.String(), profile) {
			t.Fatalf("unexpected neutral response: %s (%v)", w.Body, err)
		}
	}
	read := call(t, neutral.handler, "HEAD", path, "", ownerToken, nil)
	status(t, read, http.StatusNotImplemented)
	if read.Body.Len() != 0 || read.Header().Get("Content-Length") == "" {
		t.Fatal("neutral HEAD changed response format", read.Header())
	}
	stored, err := accountRepo.Get(ctx, account.ID)
	if err != nil || !reflect.DeepEqual(stored, account) {
		t.Fatalf("neutral edition changed the saved AWS account: %v", err)
	}
	storedPolicy, err := policyRepo.GetPolicy(ctx, access.AWSAccount, account.ID)
	if err != nil || !reflect.DeepEqual(storedPolicy, policy) {
		t.Fatalf("neutral edition changed the saved AWS resource policy: %v", err)
	}
	neutral.Close()
	if !builtinAWSConsoleEditionDisabled {
		fallback, err := newApplication(ctx, f.store, f.options)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(fallback.Close)
		verifyDefault(fallback.handler)
	}
}
