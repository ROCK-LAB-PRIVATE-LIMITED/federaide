package llm

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/rock-lab/fedlite/internal/androiddns"
)

func init() {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	fallback := transport.DialContext
	resolverDialer := net.Dialer{Timeout: 3 * time.Second}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if _, err := netip.ParseAddr(host); err == nil {
			return fallback(ctx, network, address)
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		socket, err := resolverDialer.DialContext(ctx, "unix", "/dev/socket/dnsproxyd")
		if err != nil {
			// Chrooted installations may expose conventional DNS instead.
			return fallback(ctx, network, address)
		}
		ips, err := androiddns.LookupIP(ctx, socket, host)
		_ = socket.Close()
		if err != nil {
			return nil, err
		}

		// Give another address a chance when the first route is unreachable.
		dialer := net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}
		var firstErr error
		for i, ip := range ips {
			if i == len(ips)-1 {
				dialer.Timeout = 0 // Use the remainder of the overall dial deadline.
			}
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			if firstErr == nil {
				firstErr = err
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		return nil, firstErr
	}
	providerTransport = transport
}
