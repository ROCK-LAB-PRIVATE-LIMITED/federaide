package tests

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"testing"

	"github.com/rock-lab/fedlite/internal/androiddns"
)

func TestAndroidSystemDNSAddressOrder(t *testing.T) {
	client, conn := net.Pipe()
	defer client.Close()
	server := make(chan error, 1)
	go func() {
		defer conn.Close()
		command, err := bufio.NewReader(conn).ReadString(0)
		if err == nil && command != "getaddrinfo provider.test ^ 0 0 1 6 0\x00" {
			err = io.ErrUnexpectedEOF
		}
		if err != nil {
			server <- err
			return
		}
		if _, err := conn.Write([]byte("222\x00")); err != nil {
			server <- err
			return
		}
		ip6 := make([]byte, 28)
		copy(ip6[8:], net.ParseIP("2001:db8::1").To16())
		ip4 := make([]byte, 16)
		copy(ip4[4:], net.ParseIP("192.0.2.1").To4())
		for _, item := range []struct {
			family uint32
			addr   []byte
		}{{10, ip6}, {2, ip4}} {
			fields := [6]uint32{1, 0, item.family, 1, 6, uint32(len(item.addr))}
			if err := binary.Write(conn, binary.BigEndian, fields); err != nil {
				server <- err
				return
			}
			if _, err := conn.Write(item.addr); err != nil {
				server <- err
				return
			}
			if err := binary.Write(conn, binary.BigEndian, uint32(0)); err != nil {
				server <- err
				return
			}
		}
		server <- binary.Write(conn, binary.BigEndian, uint32(0))
	}()

	addresses, err := androiddns.LookupIP(t.Context(), client, "provider.test")
	if err != nil {
		t.Fatal(err)
	}
	if err := <-server; err != nil {
		t.Fatal(err)
	}
	if len(addresses) != 2 || addresses[0].String() != "2001:db8::1" || addresses[1].String() != "192.0.2.1" {
		t.Fatalf("unexpected addresses: %v", addresses)
	}
}

func TestAndroidRejectsIncompleteResolverResults(t *testing.T) {
	var packet bytes.Buffer
	packet.WriteString("222\x00")
	write := func(v any) {
		if err := binary.Write(&packet, binary.BigEndian, v); err != nil {
			t.Fatal(err)
		}
	}
	write([6]uint32{1, 0, 10, 1, 6, 28})
	ip := make([]byte, 28)
	copy(ip[8:], net.ParseIP("fe80::1").To16())
	binary.NativeEndian.PutUint32(ip[24:], 7)
	packet.Write(ip)
	write(uint32(4))
	packet.WriteString("name")
	write(uint32(0))
	lookup := func(data []byte) ([]net.IPAddr, error) {
		client, peer := net.Pipe()
		defer client.Close()
		go func() {
			defer peer.Close()
			if _, err := bufio.NewReader(peer).ReadString(0); err == nil {
				_, _ = peer.Write(data)
			}
		}()
		return androiddns.LookupIP(t.Context(), client, "provider.test")
	}
	all := packet.Bytes()
	for i := 0; i < len(all); i++ {
		if result, err := lookup(all[:i]); err == nil || len(result) > 0 {
			t.Fatalf("accepted truncated response at byte %d: %v", i, result)
		}
	}
	if result, err := lookup(all); err != nil || len(result) != 1 || result[0].String() != "fe80::1%7" {
		t.Fatalf("lost IPv6 scope: %v %v", result, err)
	}
	for _, reply := range []string{"500\x00", "222\x00\x00\x00\x00\x00"} {
		if _, err := lookup([]byte(reply)); err == nil {
			t.Errorf("accepted empty or failed result: %q", reply)
		}
	}
	for _, host := range []string{"", "a b", "a\x00b", "a^b"} {
		if _, err := androiddns.LookupIP(t.Context(), nil, host); err == nil {
			t.Errorf("accepted invalid host %q", host)
		}
	}
}
