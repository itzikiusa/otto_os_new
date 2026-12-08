package hostreceipt

import "context"

// Registration is an owned host attribution lease. An error can be a joined
// historical diagnostic; ShutdownComplete distinguishes it from pending work.
// Hosts must retain and retry any nonjoined owner before tearing down resources.
type Registration interface {
	Close(context.Context) error
	ShutdownComplete() bool
}
