package voxfederaide

import (
	"net/netip"
	"slices"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

func TestMulticastVoiceReplyFiltersHostAndAddress(t *testing.T) {
	makeAnswer := func(name string, ip [4]byte, ttl uint32) dnsmessage.Resource {
		return dnsmessage.Resource{
			Header: dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName(name), Class: dnsmessage.ClassINET, TTL: ttl},
			Body:   &dnsmessage.AResource{A: ip},
		}
	}
	response := dnsmessage.Message{Header: dnsmessage.Header{ID: 1, Response: true}, Answers: []dnsmessage.Resource{
		makeAnswer(discoveryName, [4]byte{8, 8, 8, 8}, 30),
		makeAnswer(discoveryName, [4]byte{127, 0, 0, 1}, 30),
		makeAnswer(discoveryName, [4]byte{192, 168, 1, 3}, 0),
		makeAnswer("other.local.", [4]byte{192, 168, 1, 4}, 30),
		makeAnswer("VoxFederaide.local.", [4]byte{192, 168, 1, 5}, 30),
	}}
	packet, err := response.Pack()
	if err != nil {
		t.Fatal(err)
	}
	if addrs := mdnsVoiceAddresses(packet, discoveryName); !slices.Equal(addrs, []netip.Addr{netip.MustParseAddr("192.168.1.5")}) {
		t.Fatalf("mDNS targets: %v", addrs)
	}
}
