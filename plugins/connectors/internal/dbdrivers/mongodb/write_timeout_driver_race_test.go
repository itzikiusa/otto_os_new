package mongodb

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// The actual driver maps a deadline-backed socket timeout to a wrapped
// context.DeadlineExceeded before the context timer must publish Err(). Force
// that ordering without sleeping or replacing MongoDB command/error handling.
type writeDeadlineRaceDialer struct {
	acknowledged <-chan struct{}
	injected     *atomic.Bool
}

func (d writeDeadlineRaceDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	return &writeDeadlineRaceConn{Conn: conn, acknowledged: d.acknowledged, injected: d.injected}, nil
}

type writeDeadlineRaceConn struct {
	net.Conn
	writeSent    atomic.Bool
	acknowledged <-chan struct{}
	injected     *atomic.Bool
}

func (c *writeDeadlineRaceConn) Write(payload []byte) (int, error) {
	n, err := c.Conn.Write(payload)
	if err == nil && n == len(payload) && bytes.Contains(payload, []byte("\x02update\x00")) {
		c.writeSent.Store(true)
	}
	return n, err
}
func (c *writeDeadlineRaceConn) Read(dst []byte) (int, error) {
	if !c.writeSent.Load() {
		return c.Conn.Read(dst)
	}
	select {
	case <-c.acknowledged:
		c.injected.Store(true)
		return 0, &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}
	case <-time.After(time.Second):
		return 0, errors.New("fixture never received the actual update command")
	}
}
func writeTimeoutClient(t *testing.T, f *mongoWire, dialer options.ContextDialer) *mongo.Client {
	t.Helper()
	opts := options.Client().ApplyURI(fmt.Sprintf("mongodb://127.0.0.1:%d/?directConnection=true", f.port)).SetRetryWrites(false).SetServerSelectionTimeout(time.Second)
	if dialer != nil {
		opts.SetDialer(dialer)
	}
	client, err := mongo.Connect(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := client.Disconnect(ctx); err != nil {
			t.Error(err)
		}
	})
	return client
}
func TestWriteTimeoutWrappedDriverDeadlineWarnsBeforeContextTimerFires(t *testing.T) {
	f := startMongoWire(t, false)
	acknowledged := make(chan struct{})
	var once sync.Once
	var injected atomic.Bool
	f.mu.Lock()
	f.reply = func(command bson.D) bson.D {
		if command[0].Key == "update" {
			once.Do(func() { close(acknowledged) })
			return bson.D{{Key: "ok", Value: 1.0}, {Key: "n", Value: int32(1)}, {Key: "nModified", Value: int32(1)}}
		}
		return bson.D{{Key: "ok", Value: 1.0}}
	}
	f.mu.Unlock()
	client := writeTimeoutClient(t, f, writeDeadlineRaceDialer{acknowledged: acknowledged, injected: &injected})
	parsed, err := parseCommand("db.c.updateOne({},{$set:{x:1}})")
	if err != nil {
		t.Fatal(err)
	}
	parent, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	result, err := executeNative(parent, client.Database("chosen"), parsed, model.QueryRequest{TimeoutMS: uintPtr(2000)}, "")
	if !injected.Load() {
		t.Fatal("actual driver deadline-backed read boundary was not reached", err)
	}
	if parent.Err() != nil {
		t.Fatal("parent cancellation masked the local write deadline case", parent.Err())
	}
	if err == nil || !strings.Contains(err.Error(), "mongodb: write timed out after 2000ms (client-side — the server may still complete it)") {
		t.Fatal("driver deadline was not surfaced as ambiguous write completion", err)
	}
	if result.RowsAffected != nil || len(result.Rows) != 0 {
		t.Fatal("timed-out write claimed successful rows", result)
	}
	f.mu.Lock()
	updates := 0
	for _, command := range f.commands {
		if command[0].Key == "update" {
			updates++
		}
	}
	f.mu.Unlock()
	if updates != 1 {
		t.Fatal("write timeout replayed mutation", updates)
	}
}
func TestWriteTimeoutServerMaxTimeCauseIsNotClientDeadline(t *testing.T) {
	f := startMongoWire(t, false)
	f.mu.Lock()
	f.reply = func(command bson.D) bson.D {
		if command[0].Key == "update" {
			return bson.D{{Key: "ok", Value: 0.0}, {Key: "code", Value: int32(50)}, {Key: "codeName", Value: "MaxTimeMSExpired"}, {Key: "errmsg", Value: "server-side time budget expired"}}
		}
		return bson.D{{Key: "ok", Value: 1.0}}
	}
	f.mu.Unlock()
	client := writeTimeoutClient(t, f, nil)
	parsed, err := parseCommand("db.c.updateOne({},{$set:{x:1}})")
	if err != nil {
		t.Fatal(err)
	}
	parent, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err = executeNative(parent, client.Database("chosen"), parsed, model.QueryRequest{TimeoutMS: uintPtr(2000)}, "")
	var server mongo.CommandError
	if !errors.As(err, &server) || server.Code != 50 || !mongo.IsTimeout(err) {
		t.Fatal("actual server maxTime timeout cause was lost", err)
	}
	if strings.Contains(err.Error(), "client-side — the server may still complete it") {
		t.Fatal("server maxTime cause mislabeled as client-side deadline", err)
	}
}
