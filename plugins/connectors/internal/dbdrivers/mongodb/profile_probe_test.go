package mongodb

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

type profileProber interface {
	Probe(context.Context, model.Config, *string) (model.TestResult, error)
}

func TestProfileProbePingsAdminAndUsesCachedBuildInfo(t *testing.T) {
	fixture := startMongoWire(t, true)
	var pings, buildInfos atomic.Int32
	fixture.mu.Lock()
	fixture.reply = func(command bson.D) bson.D {
		database, _ := docValue(command, "$db")
		if database != "admin" {
			t.Errorf("probe selected database %v instead of admin", database)
		}
		switch command[0].Key {
		case "ping":
			pings.Add(1)
			return bson.D{{Key: "ok", Value: 1.0}}
		case "buildInfo":
			buildInfos.Add(1)
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "version", Value: "8.fixture"}}
		default:
			t.Errorf("unexpected probe command %q", command[0].Key)
			return bson.D{{Key: "ok", Value: 0.0}, {Key: "code", Value: int32(13)}, {Key: "errmsg", Value: "fixture denies this operation"}}
		}
	}
	fixture.mu.Unlock()

	driver := New()
	prober, ok := any(driver).(profileProber)
	if !ok {
		t.Fatal("driver lacks the saved-profile connectivity probe")
	}
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: fixture.port, Database: stringPtr("fixture")})
	t.Cleanup(func() { driver.Close(context.Background(), cfg.CacheKey()) })
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()

	for _, cached := range []*string{nil, stringPtr("8.fixture")} {
		result, err := prober.Probe(ctx, cfg, cached)
		if err != nil || !result.OK || result.Message != "connected" || result.LatencyMS == nil ||
			result.ServerVersion == nil || *result.ServerVersion != "8.fixture" {
			t.Fatalf("wrong connectivity result: %+v, %v", result, err)
		}
	}
	if pings.Load() != 2 || buildInfos.Load() != 1 {
		t.Fatalf("ping/buildInfo counts = %d/%d, want 2/1", pings.Load(), buildInfos.Load())
	}
}

func TestProfileProbeReturnsMongoAuthFailureWithoutBuildInfo(t *testing.T) {
	fixture := startMongoWire(t, true)
	var authStarts, pings, buildInfos atomic.Int32
	fixture.mu.Lock()
	fixture.reply = func(command bson.D) bson.D {
		switch command[0].Key {
		case "saslStart":
			authStarts.Add(1)
			return bson.D{{Key: "ok", Value: 0.0}, {Key: "code", Value: int32(18)}, {Key: "codeName", Value: "AuthenticationFailed"}, {Key: "errmsg", Value: "fixture rejected credential"}}
		case "ping":
			pings.Add(1)
		case "buildInfo":
			buildInfos.Add(1)
		}
		return bson.D{{Key: "ok", Value: 1.0}}
	}
	fixture.mu.Unlock()

	driver := New()
	prober, ok := any(driver).(profileProber)
	if !ok {
		t.Fatal("driver lacks the saved-profile connectivity probe")
	}
	cfg := model.FromConfig(dbconfig.ResolvedConfig{
		Host: "127.0.0.1", Port: fixture.port, User: stringPtr("fixture"), Password: stringPtr("rejected"),
		Params: map[string]json.RawMessage{"auth_source": json.RawMessage(`"admin"`)},
	})
	t.Cleanup(func() { driver.Close(context.Background(), cfg.CacheKey()) })
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	result, err := prober.Probe(ctx, cfg, stringPtr("8.fixture"))
	if err != nil || result.OK || result.LatencyMS != nil || result.ServerVersion != nil ||
		result.Message != "MongoDB authentication failed. Check the credentials and authentication database.\nCODE: 18 AuthenticationFailed" {
		t.Fatalf("failure was not an auth-refresh-compatible TestResult: %+v, %v", result, err)
	}
	if authStarts.Load() != 1 || pings.Load() != 0 || buildInfos.Load() != 0 {
		t.Fatalf("auth failure should not repeat the probe: saslStart=%d ping=%d buildInfo=%d",
			authStarts.Load(), pings.Load(), buildInfos.Load())
	}
}

func TestProfileProbeKeepsUnrelatedMongoCommandError(t *testing.T) {
	denied := mongo.CommandError{Code: 13, Name: "Unauthorized", Message: "fixture denies ping"}
	if got := profileProbeFailure(denied); got != denied.Error() {
		t.Fatalf("unauthorized command diagnostic changed: %q", got)
	}
}

func TestProfileProbeDoesNotRepeatPingAfterLostReply(t *testing.T) {
	fixture := startMongoWire(t, true)
	var pings atomic.Int32
	fixture.mu.Lock()
	fixture.reply = func(command bson.D) bson.D {
		if command[0].Key == "ping" {
			pings.Add(1)
			// Returning no BSON response closes the socket after the server
			// received the command.
			return nil
		}
		return bson.D{{Key: "ok", Value: 1.0}}
	}
	fixture.mu.Unlock()

	driver := New()
	prober, ok := any(driver).(profileProber)
	if !ok {
		t.Fatal("driver lacks the saved-profile connectivity probe")
	}
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: fixture.port})
	t.Cleanup(func() { driver.Close(context.Background(), cfg.CacheKey()) })
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	result, err := prober.Probe(ctx, cfg, nil)
	if err != nil || result.OK || result.LatencyMS != nil || result.ServerVersion != nil || pings.Load() != 1 {
		t.Fatalf("lost reply returned %+v, %v; ping dispatched %d times", result, err, pings.Load())
	}
}
