package workflows

import (
	"context"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/reportdelivery"
	"otto/internal/secrets"
	"testing"
)

func TestWorkflowDeliveryRequiresSameActualMetadataCredentialsAndTransports(t *testing.T) {
	s, store, _, _ := workflowService(t)
	_, foreign, _, _ := workflowService(t)
	credentials := secrets.NewFileStore(t.TempDir())
	transports := channels.NewTransports(channels.TransportOptions{})
	delivery, e := reportdelivery.New(context.Background(), reportdelivery.Options{Store: store.db, Secrets: credentials, Transports: transports})
	if e != nil {
		t.Fatal(e)
	}
	defer delivery.Close()
	options := s.o
	options.Channels = &WorkflowChannelHost{Integrations: channelsrepo.NewIntegrationsRepo(store.db), Secrets: credentials, Transports: transports}
	options.Delivery = delivery
	owned, e := NewService(options)
	if e != nil {
		t.Fatal(e)
	}
	owned.Close()
	if got := delivery.Deliver(context.Background(), "w", nil, "name", []byte(`{"type":"none"}`), "", ""); got.Error != nil {
		t.Fatal("workflow closed borrowed delivery", got)
	}
	for _, mode := range []string{"metadata", "credentials", "transports", "store", "missing-channel-host"} {
		t.Run(mode, func(t *testing.T) {
			current := options
			host := *options.Channels
			current.Channels = &host
			switch mode {
			case "metadata":
				host.Integrations = channelsrepo.NewIntegrationsRepo(foreign.db)
			case "credentials":
				host.Secrets = secrets.NewFileStore(t.TempDir())
			case "transports":
				host.Transports = channels.NewTransports(channels.TransportOptions{})
			case "store":
				other, e := reportdelivery.New(context.Background(), reportdelivery.Options{Store: foreign.db, Secrets: credentials, Transports: transports})
				if e != nil {
					t.Fatal(e)
				}
				defer other.Close()
				current.Delivery = other
			case "missing-channel-host":
				current.Channels = nil
			}
			if child, e := NewService(current); e == nil {
				child.Close()
				t.Fatal("foreign delivery authority accepted", mode)
			}
		})
	}
}
