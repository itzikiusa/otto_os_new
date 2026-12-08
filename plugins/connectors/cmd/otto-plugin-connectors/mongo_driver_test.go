package main

import (
	"context"
	"testing"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/mongodb"
)

func TestMongoWorkerOffersOnlyNativeReadOperations(t *testing.T) {
	for _, tc := range []struct {
		statement string
		allowed   bool
	}{
		{"db.items.find({score: 4})", true},
		{"db.items.countDocuments({})", true},
		{"db.items.aggregate([{$match: {a: 1}}])", true},
		{"db.items.aggregate([{$out: 'other'}])", false},
		{"db.items.find({}); db.items.deleteMany({})", false},
		{"db.items.find().skip(1)", false},
		{"db.items.find().maxTimeMS(100)", false},
		{"SELECT * FROM items", false},
		{"let output = db.items.find(); print(output);", false},
	} {
		query := model.QueryRequest{Statement: tc.statement}
		if got := mongoCanRun(&query); got != tc.allowed {
			t.Errorf("MongoDB worker support for %q = %v, want %v", tc.statement, got, tc.allowed)
		}
	}
}

func TestMongoWorkerRejectsMutationBeforeOpeningDatabase(t *testing.T) {
	instance := mongodb.New()
	_, err := runMongoQuery(context.Background(), instance, &mongoExecution{
		query: model.QueryRequest{Statement: "db.items.deleteMany({})", ConfirmWrite: true},
	})
	if err == nil || redisProblem(err).Code != "invalid" {
		t.Fatalf("the daemon's unsafe statement crossed the native read boundary: %v", err)
	}
}

func TestMongoWorkerConnectivityCapabilityUsesNoConfig(t *testing.T) {
	worker := mongodb.New()
	result, err := dispatchMongo(context.Background(), worker, mongoRequest{Operation: "supports_test"}, nil)
	if err != nil || result != true {
		t.Fatalf("config-free connectivity capability = %v, %v", result, err)
	}
	if _, err := dispatchMongo(context.Background(), worker, mongoRequest{Operation: "test"}, nil); err == nil || redisProblem(err).Code != "invalid" {
		t.Fatalf("connectivity test accepted missing resolved config: %v", err)
	}
}
