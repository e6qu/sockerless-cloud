//go:build linux

package main

import (
	"encoding/binary"
	"net/netip"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func TestNetlinkMessagesCarryTheAddressAndTheLinkFlags(t *testing.T) {
	msg := newAddrMessage(3, netip.MustParsePrefix("10.62.1.20/24"))
	parsed, err := syscall.ParseNetlinkMessage(msg)
	if err != nil || len(parsed) != 1 {
		t.Fatalf("parse: %v (%d messages)", err, len(parsed))
	}
	if parsed[0].Header.Type != unix.RTM_NEWADDR || parsed[0].Header.Flags&unix.NLM_F_ACK == 0 {
		t.Fatalf("header %+v", parsed[0].Header)
	}
	data := parsed[0].Data
	if data[0] != unix.AF_INET || data[1] != 24 || binary.NativeEndian.Uint32(data[4:]) != 3 {
		t.Fatalf("ifaddrmsg %v", data[:unix.SizeofIfAddrmsg])
	}
	attrs, err := syscall.ParseNetlinkRouteAttr(&parsed[0])
	if err != nil || len(attrs) != 2 {
		t.Fatalf("attributes: %v (%d)", err, len(attrs))
	}
	for _, a := range attrs {
		if string(a.Value) != string([]byte{10, 62, 1, 20}) || (a.Attr.Type != unix.IFA_LOCAL && a.Attr.Type != unix.IFA_ADDRESS) {
			t.Fatalf("attribute %+v", a)
		}
	}
	up := linkUpMessage(3)
	parsed, err = syscall.ParseNetlinkMessage(up)
	if err != nil || len(parsed) != 1 || parsed[0].Header.Type != unix.RTM_NEWLINK {
		t.Fatalf("link up: %v %+v", err, parsed)
	}
	info := parsed[0].Data
	if binary.NativeEndian.Uint32(info[4:]) != 3 || binary.NativeEndian.Uint32(info[8:])&unix.IFF_UP == 0 || binary.NativeEndian.Uint32(info[12:])&unix.IFF_UP == 0 {
		t.Fatalf("ifinfomsg %v", info)
	}
}

func TestRouteMessagesNameTheGatewayAndTheDefaultRoute(t *testing.T) {
	msg := newDefaultRouteMessage(2, netip.MustParseAddr("10.62.1.3"))
	parsed, err := syscall.ParseNetlinkMessage(msg)
	if err != nil || len(parsed) != 1 {
		t.Fatalf("parse: %v (%d messages)", err, len(parsed))
	}
	h := parsed[0].Header
	if h.Type != unix.RTM_NEWROUTE || h.Flags&unix.NLM_F_REPLACE == 0 || h.Flags&unix.NLM_F_CREATE == 0 || h.Flags&unix.NLM_F_ACK == 0 {
		t.Fatalf("header %+v", h)
	}
	data := parsed[0].Data
	if data[0] != unix.AF_INET || data[1] != 0 || data[4] != unix.RT_TABLE_MAIN || data[7] != unix.RTN_UNICAST {
		t.Fatalf("rtmsg %v", data[:unix.SizeofRtMsg])
	}
	attrs, err := syscall.ParseNetlinkRouteAttr(&parsed[0])
	if err != nil || len(attrs) != 2 {
		t.Fatalf("attributes: %v (%d)", err, len(attrs))
	}
	seen := map[uint16]string{}
	for _, a := range attrs {
		seen[a.Attr.Type] = string(a.Value)
	}
	if seen[unix.RTA_GATEWAY] != string([]byte{10, 62, 1, 3}) {
		t.Fatalf("gateway attribute %v", []byte(seen[unix.RTA_GATEWAY]))
	}
	if binary.NativeEndian.Uint32([]byte(seen[unix.RTA_OIF])) != 2 {
		t.Fatalf("interface attribute %v", []byte(seen[unix.RTA_OIF]))
	}
	del, err := syscall.ParseNetlinkMessage(delDefaultRouteMessage())
	if err != nil || len(del) != 1 || del[0].Header.Type != unix.RTM_DELROUTE || del[0].Data[1] != 0 {
		t.Fatalf("delete: %v %+v", err, del)
	}
}

func TestHostRouteMessageNamesTheDestinationAndItsNextHop(t *testing.T) {
	msg := newRouteMessage(netip.MustParsePrefix("169.254.169.254/32"), netip.MustParseAddr("10.62.1.2"))
	parsed, err := syscall.ParseNetlinkMessage(msg)
	if err != nil || len(parsed) != 1 || parsed[0].Header.Type != unix.RTM_NEWROUTE {
		t.Fatalf("parse: %v %+v", err, parsed)
	}
	if parsed[0].Data[1] != 32 {
		t.Fatalf("destination length %d, want 32", parsed[0].Data[1])
	}
	attrs, err := syscall.ParseNetlinkRouteAttr(&parsed[0])
	if err != nil {
		t.Fatal(err)
	}
	seen := map[uint16]string{}
	for _, a := range attrs {
		seen[a.Attr.Type] = string(a.Value)
	}
	if seen[unix.RTA_DST] != string([]byte{169, 254, 169, 254}) || seen[unix.RTA_GATEWAY] != string([]byte{10, 62, 1, 2}) {
		t.Fatalf("attributes %v", seen)
	}
	if err := addRoutes([]guestRoute{{Destination: "not-a-prefix", Via: "10.62.1.2"}}); err == nil {
		t.Fatal("a route with no IPv4 prefix was accepted")
	}
}

func TestIPv6MessagesCarryTheAddressAndTheGateway(t *testing.T) {
	addr := netip.MustParsePrefix("2600:1f18:4:5::1a/56")
	parsed, err := syscall.ParseNetlinkMessage(newAddr6Message(4, addr))
	if err != nil || len(parsed) != 1 || parsed[0].Header.Type != unix.RTM_NEWADDR {
		t.Fatalf("address: %v %+v", err, parsed)
	}
	data := parsed[0].Data
	if data[0] != unix.AF_INET6 || data[1] != 56 || data[2]&unix.IFA_F_NODAD == 0 || binary.NativeEndian.Uint32(data[4:]) != 4 {
		t.Fatalf("ifaddrmsg %v", data[:unix.SizeofIfAddrmsg])
	}
	attrs, err := syscall.ParseNetlinkRouteAttr(&parsed[0])
	want := addr.Addr().As16()
	if err != nil || len(attrs) != 1 || attrs[0].Attr.Type != unix.IFA_ADDRESS || string(attrs[0].Value) != string(want[:]) {
		t.Fatalf("attributes: %v %+v", err, attrs)
	}
	gateway := netip.MustParseAddr("2600:1f18:4::1")
	parsed, err = syscall.ParseNetlinkMessage(newDefaultRoute6Message(4, gateway))
	if err != nil || len(parsed) != 1 || parsed[0].Header.Type != unix.RTM_NEWROUTE {
		t.Fatalf("route: %v %+v", err, parsed)
	}
	if parsed[0].Data[0] != unix.AF_INET6 || parsed[0].Data[1] != 0 {
		t.Fatalf("rtmsg %v", parsed[0].Data[:unix.SizeofRtMsg])
	}
	attrs, err = syscall.ParseNetlinkRouteAttr(&parsed[0])
	if err != nil {
		t.Fatal(err)
	}
	gw := gateway.As16()
	seen := map[uint16]string{}
	for _, a := range attrs {
		seen[a.Attr.Type] = string(a.Value)
	}
	if seen[unix.RTA_GATEWAY] != string(gw[:]) || binary.NativeEndian.Uint32([]byte(seen[unix.RTA_OIF])) != 4 {
		t.Fatalf("route attributes %v", seen)
	}
}
