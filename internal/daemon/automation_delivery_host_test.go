package daemon

import (
	"context"
	"otto/internal/channels"
	"otto/internal/reportdelivery"
	"otto/internal/secrets"
	"testing"
)

func TestAutomationHostBorrowsExactRootDeliveryAndPreservesStandaloneOwnership(t *testing.T) {
	f := newAutomationHostFixture(t)
	ctx := context.Background()
	transports := channels.NewTransports(channels.TransportOptions{})
	shared, e := reportdelivery.New(f.base.ctx, reportdelivery.Options{Store: f.base.store, Secrets: f.options.Secrets, Transports: transports})
	if e != nil {
		t.Fatal(e)
	}
	defer shared.Close()
	options := f.options
	options.Transports = transports
	options.Delivery = shared
	runtime, e := composeAutomation(f.base.ctx, f.base.store, f.base.tokens, f.base.policy, f.base.manager, f.base.providers, f.base.bus, options)
	if e != nil {
		t.Fatal(e)
	}
	if runtime.delivery != shared {
		runtime.Close()
		t.Fatal("a second sender was constructed")
	}
	runtime.Close()
	if got := shared.Deliver(ctx, f.base.session.WorkspaceID, nil, "none", []byte(`{"type":"none"}`), "", ""); got.Error != nil {
		t.Fatal("borrower closed root sender", got)
	}
	for _, mode := range []string{"secrets", "transports", "implicit-transports", "store"} {
		t.Run(mode, func(t *testing.T) {
			current := options
			switch mode {
			case "secrets":
				current.Secrets = secrets.NewFileStore(t.TempDir())
			case "transports":
				current.Transports = channels.NewTransports(channels.TransportOptions{})
			case "implicit-transports":
				current.Transports = nil
			case "store":
				copyStore := *f.base.store
				other, e := reportdelivery.New(f.base.ctx, reportdelivery.Options{Store: &copyStore, Secrets: f.options.Secrets, Transports: transports})
				if e != nil {
					t.Fatal(e)
				}
				defer other.Close()
				current.Delivery = other
			}
			if got, e := composeAutomation(f.base.ctx, f.base.store, f.base.tokens, f.base.policy, f.base.manager, f.base.providers, f.base.bus, current); e == nil {
				got.Close()
				t.Fatal("foreign delivery accepted", mode)
			}
			if result := shared.Deliver(ctx, f.base.session.WorkspaceID, nil, "none", []byte(`{"type":"none"}`), "", ""); result.Error != nil {
				t.Fatal("failed borrower closed shared sender", result)
			}
		})
	}
	f.runtime.Close()
	if result := f.runtime.delivery.Deliver(ctx, f.base.session.WorkspaceID, nil, "none", []byte(`{"type":"none"}`), "", ""); result.Error == nil {
		t.Fatal("standalone owner did not close its sender")
	}
}
