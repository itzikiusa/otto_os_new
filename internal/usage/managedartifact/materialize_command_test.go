package managedartifact

import (
	"context"
	"io"
	"otto/internal/ownedcommand"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
)

type probeFixtureProcess struct {
	out, errout io.ReadCloser
	wait        func(context.Context) error
	close       func(context.Context) error
	joined      bool
}

func (p *probeFixtureProcess) Input() io.WriteCloser           { return discardProbeInput{} }
func (p *probeFixtureProcess) Output() io.ReadCloser           { return p.out }
func (p *probeFixtureProcess) ErrorOutput() io.ReadCloser      { return p.errout }
func (p *probeFixtureProcess) Wait(ctx context.Context) error  { return p.wait(ctx) }
func (p *probeFixtureProcess) Close(ctx context.Context) error { return p.close(ctx) }
func (p *probeFixtureProcess) Joined() bool                    { return p.joined }

type discardProbeInput struct{}

func (discardProbeInput) Write(p []byte) (int, error) { return len(p), nil }
func (discardProbeInput) Close() error                { return nil }

func TestMaterializeProbeJoinsOriginalOwnerBeforeReturn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		done := make(chan error, 1)
		p := &probeFixtureProcess{out: io.NopCloser(strings.NewReader("ClickHouse 26.10")), errout: io.NopCloser(strings.NewReader("")), wait: func(context.Context) error { return nil }}
		p.close = func(context.Context) error { close(entered); <-release; p.joined = true; return nil }
		go func() {
			done <- probeMaterialization(context.Background(), "/owned/clickhouse", "/owned", func(ctx context.Context, c ownedcommand.Command) (materializationProcess, error) {
				if c.Program != "/owned/clickhouse" || c.Dir != "/owned" || len(c.Args) != 1 || c.Args[0] != "--version" {
					t.Error("wrong literal probe", c)
				}
				return p, nil
			})
		}()
		<-entered
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("returned before positive original owner join")
		default:
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestMaterializeProbeOutputLimitCancelsAndJoins(t *testing.T) {
	var once sync.Once
	var childContext context.Context
	p := &probeFixtureProcess{out: io.NopCloser(strings.NewReader(strings.Repeat("x", (64<<10)+1))), errout: io.NopCloser(strings.NewReader(""))}
	p.wait = func(ctx context.Context) error { <-childContext.Done(); return childContext.Err() }
	p.close = func(context.Context) error { once.Do(func() { p.joined = true }); return nil }
	err := probeMaterialization(context.Background(), "/owned/clickhouse", "/owned", func(ctx context.Context, c ownedcommand.Command) (materializationProcess, error) {
		childContext = ctx
		return p, nil
	})
	if err == nil || !p.joined || childContext.Err() == nil {
		t.Fatal("unbounded output did not cancel/join original owner", err, p.joined)
	}
}
