//go:build otto_installed_qualification && (darwin || linux)

package daemon

import (
	"context"
	"errors"
	"fmt"
	"otto/internal/desktopipc"
	"testing"
)

func TestPeerDiagnosticCategoriesDoNotReflectErrorPayload(t *testing.T) {
	const private = "synthetic-private-credential-and-path"
	cases := []struct {
		err  error
		want string
	}{
		{nil, "ok"}, {errors.New(private), "other"},
		{fmt.Errorf("%s: %w", private, context.Canceled), "canceled"},
		{fmt.Errorf("%s: %w", private, desktopipc.ErrUnauthorized), "ipc-unauthorized"},
	}
	for _, c := range cases {
		if got := peerDiagnosticCategory(c.err); got != c.want {
			t.Fatalf("category got %q want %q", got, c.want)
		}
	}
}
