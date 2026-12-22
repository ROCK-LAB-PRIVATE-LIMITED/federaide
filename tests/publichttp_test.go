package tests

import (
	"context"
	"errors"
	"net"
	"syscall"
	"testing"

	"github.com/rock-lab/fedlite/internal/publichttp"
)

func TestPublicDialPreservesFailureAndCancellation(t *testing.T) {
	refused := errors.New("test dial blocked before connect")
	calls := 0
	dialer := &net.Dialer{Control: func(network, address string, _ syscall.RawConn) error {
		calls++
		if address != "8.8.8.8:443" {
			t.Errorf("unexpected destination %s", address)
		}
		return refused
	}}
	if _, err := publichttp.Dial(t.Context(), dialer, "tcp", "missing-port"); err == nil || calls != 0 {
		t.Fatal("malformed address reached dialer")
	}
	if _, err := publichttp.Dial(t.Context(), dialer, "tcp", "[::ffff:8.8.8.8]:443"); !errors.Is(err, refused) || calls != 1 {
		t.Fatalf("lost dial failure %v, calls %d", err, calls)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := publichttp.Dial(ctx, dialer, "tcp", "127.0.0.1:443"); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost cancellation %v", err)
	}
}
