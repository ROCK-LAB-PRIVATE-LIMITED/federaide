package voxfederaide

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const discoveryName = "voxfederaide.local."
const legacyHost = "fed" + "voice"

// lookupMDNS asks for a unicast answer to an mDNS query. This works on clients
// whose ordinary DNS resolver does not handle .local names.
func lookupMDNS(ctx context.Context, hostname string) ([]netip.Addr, error) {
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	name := dnsmessage.MustNewName(hostname)
	query := dnsmessage.Message{Header: dnsmessage.Header{ID: 1}, Questions: []dnsmessage.Question{
		{Name: name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET},
	}}
	packet, err := query.Pack()
	if err != nil {
		return nil, err
	}
	group := net.UDPAddrFromAddrPort(netip.MustParseAddrPort("224.0.0.251:5353"))
	buffer := make([]byte, 1500)
	for _, window := range []time.Duration{400 * time.Millisecond, 800 * time.Millisecond, 1200 * time.Millisecond} {
		_ = conn.SetDeadline(time.Now().Add(window))
		if _, err := conn.WriteToUDP(packet, group); err != nil {
			return nil, err
		}
		for {
			n, sender, err := conn.ReadFromUDPAddrPort(buffer)
			if err != nil {
				var timeout net.Error
				if errors.As(err, &timeout) && timeout.Timeout() && ctx.Err() == nil {
					break
				}
				return nil, err
			}
			if sender.Port() == 5353 {
				if ips := mdnsVoiceAddresses(buffer[:n], hostname); len(ips) != 0 {
					return ips, nil
				}
			}
		}
	}
	return nil, &net.DNSError{Name: hostname, Err: "no mDNS reply", IsTimeout: true}
}

func mdnsVoiceAddresses(packet []byte, hostname string) []netip.Addr {
	var reply dnsmessage.Message
	if err := reply.Unpack(packet); err != nil || !reply.Response || reply.ID != 1 {
		return nil
	}
	var ips []netip.Addr
	for _, answer := range reply.Answers {
		if !strings.EqualFold(answer.Header.Name.String(), hostname) ||
			answer.Header.Class&0x7fff != dnsmessage.ClassINET || answer.Header.TTL == 0 {
			continue
		}
		a, ok := answer.Body.(*dnsmessage.AResource)
		if ok {
			ip := netip.AddrFrom4(a.A)
			if privateIP(ip) && !ip.IsLoopback() {
				ips = append(ips, ip)
			}
		}
	}
	return ips
}

func lookupVoiceLAN(ctx context.Context, network, host string) ([]netip.Addr, error) {
	name := strings.TrimSuffix(strings.ToLower(host), ".")
	if name == "voxfederaide" || name == legacyHost {
		check, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
		defer cancel()
		return net.DefaultResolver.LookupNetIP(check, network, host)
	}
	if name+"." != discoveryName && name != legacyHost+".local" {
		return net.DefaultResolver.LookupNetIP(ctx, network, host)
	}

	// Try the system resolver and LAN multicast together. Some platforms
	// route .local through the system resolver while others need raw mDNS.
	check, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		ips []netip.Addr
		err error
	}
	results := make(chan result, 2)
	go func() {
		ips, err := net.DefaultResolver.LookupNetIP(check, network, host)
		results <- result{ips, err}
	}()
	go func() {
		ips, err := lookupMDNS(check, name+".")
		results <- result{ips, err}
	}()
	var err error
	for range 2 {
		res := <-results
		if ips := privateAddresses(res.ips); res.err == nil && len(ips) != 0 {
			return ips, nil
		}
		err = errors.Join(err, res.err)
	}
	if err == nil {
		err = privateHTTPError()
	}
	return nil, err
}
