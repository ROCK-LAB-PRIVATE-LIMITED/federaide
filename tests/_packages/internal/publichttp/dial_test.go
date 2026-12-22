package publichttp

import (
	"errors"
	"net"
	"net/netip"
	"testing"
)

func TestPublicDialRefusesLocalAddresses(t *testing.T) {
	for _, address := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "100.64.0.1", "168.63.129.16", "::1", "::ffff:127.0.0.1", "64:ff9b::7f00:1"} {
		if IsPublicIP(netip.MustParseAddr(address)) {
			t.Fatalf("accepted nonpublic address %s", address)
		}
	}
	for _, address := range []string{"8.8.8.8", "2606:4700:4700::1111"} {
		if !IsPublicIP(netip.MustParseAddr(address)) {
			t.Fatalf("refused public address %s", address)
		}
	}
	for _, address := range []string{"127.0.0.1:80", "[::ffff:127.0.0.1]:443", "169.254.169.254:80"} {
		conn, err := Dial(t.Context(), &net.Dialer{}, "tcp", address)
		if conn != nil {
			conn.Close()
		}
		if !errors.Is(err, errNoPublicAddress) {
			t.Fatalf("did not reject %s before dialing: %v", address, err)
		}
	}
}
