// Package androiddns resolves hosts through Android's system DNS service.
package androiddns

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// LookupIP speaks Bionic's getaddrinfo protocol over a connection to
// dnsproxyd. It preserves the system resolver's address order.
func LookupIP(ctx context.Context, conn net.Conn, host string) ([]net.IPAddr, error) {
	if host == "" || len(host) > 254 || strings.ContainsAny(host, "\x00 \n\r\t^'\x22") {
		return nil, &net.DNSError{Err: "invalid host name", Name: host}
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	const lookupTimeout = 10 * time.Second
	if err := conn.SetDeadline(time.Now().Add(lookupTimeout)); err != nil {
		return nil, err
	}
	// AF_UNSPEC, SOCK_STREAM, IPPROTO_TCP, and the system default network.
	if _, err := fmt.Fprintf(conn, "getaddrinfo %s ^ 0 0 1 6 0\x00", host); err != nil {
		return nil, err
	}
	addrs, err := readReply(conn)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		var timeout net.Error
		return nil, &net.DNSError{Err: err.Error(), Name: host, Server: "Android system resolver",
			IsTimeout: errors.As(err, &timeout) && timeout.Timeout()}
	}
	if len(addrs) == 0 {
		return nil, &net.DNSError{Err: "no addresses returned", Name: host, Server: "Android system resolver", IsNotFound: true}
	}
	return addrs, nil
}

func readReply(r io.Reader) ([]net.IPAddr, error) {
	var status [4]byte
	if _, err := io.ReadFull(r, status[:]); err != nil {
		return nil, err
	}
	if string(status[:3]) != "222" {
		return nil, errors.New("system lookup failed")
	}

	var result []net.IPAddr
	for range 128 {
		var more [4]byte
		if _, err := io.ReadFull(r, more[:]); err != nil {
			return nil, err
		}
		if binary.BigEndian.Uint32(more[:]) == 0 {
			return result, nil
		}
		var info [20]byte
		if _, err := io.ReadFull(r, info[:]); err != nil {
			return nil, err
		}
		family, length := binary.BigEndian.Uint32(info[4:]), binary.BigEndian.Uint32(info[16:])
		var addr [128]byte
		if length > uint32(len(addr)) {
			return nil, errors.New("invalid socket address from Android DNS")
		}
		if _, err := io.ReadFull(r, addr[:length]); err != nil {
			return nil, err
		}
		switch {
		case family == 2 && length == 16: // sockaddr_in
			result = append(result, net.IPAddr{IP: net.IPv4(addr[4], addr[5], addr[6], addr[7])})
		case family == 10 && length == 28: // sockaddr_in6
			a := net.IPAddr{IP: append(net.IP(nil), addr[8:24]...)}
			if scope := binary.NativeEndian.Uint32(addr[24:]); scope != 0 {
				a.Zone = strconv.FormatUint(uint64(scope), 10)
			}
			result = append(result, a)
		}
		var count [4]byte
		if _, err := io.ReadFull(r, count[:]); err != nil {
			return nil, err
		}
		nameLength := binary.BigEndian.Uint32(count[:])
		if nameLength > 1024 {
			return nil, errors.New("invalid canonical name from Android DNS")
		}
		if _, err := io.CopyN(io.Discard, r, int64(nameLength)); err != nil {
			return nil, err
		}
	}
	return nil, errors.New("too many addresses from Android DNS")
}
