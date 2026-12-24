//go:build linux

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// guestInterface is a further interface of the guest, eth1 onwards, with
// the address it takes; the kernel's command line configured eth0.
type guestInterface struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// configureInterfaces gives each further interface its address and brings
// it up over rtnetlink, with no route out through it: the guest's default
// route stays on eth0, as a container's stays on its first network.
func configureInterfaces(ifaces []guestInterface) error {
	for _, i := range ifaces {
		prefix, err := netip.ParsePrefix(i.Address)
		if err != nil || !prefix.Addr().Is4() {
			return fmt.Errorf("interface %s: address %q: an IPv4 prefix is required", i.Name, i.Address)
		}
		link, err := net.InterfaceByName(i.Name)
		if err != nil {
			return fmt.Errorf("interface %s: %w", i.Name, err)
		}
		if err := rtnetlink(newAddrMessage(link.Index, prefix)); err != nil {
			return fmt.Errorf("interface %s: add %s: %w", i.Name, prefix, err)
		}
		if err := rtnetlink(linkUpMessage(link.Index)); err != nil {
			return fmt.Errorf("interface %s: up: %w", i.Name, err)
		}
	}
	return nil
}

// setDefaultRoute points the guest's default route at via on the interface,
// replacing the one it has, or removes it when via is empty.
func setDefaultRoute(ifname, via string) error {
	link, err := net.InterfaceByName(ifname)
	if err != nil {
		return err
	}
	if via == "" {
		err := rtnetlink(delDefaultRouteMessage())
		if errors.Is(err, unix.ESRCH) {
			return nil
		}
		return err
	}
	gateway, err := netip.ParseAddr(via)
	if err != nil || !gateway.Is4() {
		return fmt.Errorf("gateway %q: an IPv4 address is required", via)
	}
	return rtnetlink(newDefaultRouteMessage(link.Index, gateway))
}

// newDefaultRouteMessage is RTM_NEWROUTE replacing the IPv4 default route
// with one through the gateway on the interface.
func newDefaultRouteMessage(index int, gateway netip.Addr) []byte {
	addr := gateway.As4()
	payload := defaultRouteHeader()
	payload = append(payload, rtattr(unix.RTA_GATEWAY, addr[:])...)
	oif := make([]byte, 4)
	binary.NativeEndian.PutUint32(oif, uint32(index))
	payload = append(payload, rtattr(unix.RTA_OIF, oif)...)
	return nlmsg(unix.RTM_NEWROUTE, unix.NLM_F_REQUEST|unix.NLM_F_CREATE|unix.NLM_F_REPLACE|unix.NLM_F_ACK, payload)
}

// delDefaultRouteMessage is RTM_DELROUTE for the IPv4 default route.
func delDefaultRouteMessage() []byte {
	return nlmsg(unix.RTM_DELROUTE, unix.NLM_F_REQUEST|unix.NLM_F_ACK, defaultRouteHeader())
}

// defaultRouteHeader is the rtmsg of the IPv4 default route in the main
// table: destination length zero, unicast, universe scope.
func defaultRouteHeader() []byte { return routeHeader(unix.AF_INET) }

func routeHeader(family byte) []byte {
	payload := make([]byte, unix.SizeofRtMsg)
	payload[0] = family
	payload[4] = unix.RT_TABLE_MAIN
	payload[5] = unix.RTPROT_BOOT
	payload[6] = unix.RT_SCOPE_UNIVERSE
	payload[7] = unix.RTN_UNICAST
	return payload
}

// rtnetlink sends one request and reads its acknowledgement.
func rtnetlink(msg []byte) error {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	if err := unix.Sendto(fd, msg, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	buf := make([]byte, 4096)
	n, _, err := unix.Recvfrom(fd, buf, 0)
	if err != nil {
		return err
	}
	msgs, err := syscall.ParseNetlinkMessage(buf[:n])
	if err != nil {
		return err
	}
	for _, m := range msgs {
		if m.Header.Type == unix.NLMSG_ERROR && len(m.Data) >= 4 {
			if code := int32(binary.NativeEndian.Uint32(m.Data[:4])); code != 0 {
				return unix.Errno(-code)
			}
		}
	}
	return nil
}

// configureIPv6 gives the interface its IPv6 address, with no duplicate
// address detection to wait out, and the guest its IPv6 default route; an
// interface given no address turns IPv6 off, so the guest holds only the
// IPv6 addresses its cloud interface holds, as a container does.
func configureIPv6(ifname, address, gateway string) error {
	if address == "" {
		return os.WriteFile("/proc/sys/net/ipv6/conf/"+ifname+"/disable_ipv6", []byte("1"), 0o644)
	}
	prefix, err := netip.ParsePrefix(address)
	if err != nil || !prefix.Addr().Is6() || prefix.Addr().Is4In6() {
		return fmt.Errorf("interface %s: address %q: an IPv6 prefix is required", ifname, address)
	}
	via, err := netip.ParseAddr(gateway)
	if err != nil || !via.Is6() || via.Is4In6() {
		return fmt.Errorf("interface %s: IPv6 gateway %q: an IPv6 address is required", ifname, gateway)
	}
	link, err := net.InterfaceByName(ifname)
	if err != nil {
		return fmt.Errorf("interface %s: %w", ifname, err)
	}
	if err := rtnetlink(newAddr6Message(link.Index, prefix)); err != nil {
		return fmt.Errorf("interface %s: add %s: %w", ifname, prefix, err)
	}
	if err := rtnetlink(newDefaultRoute6Message(link.Index, via)); err != nil {
		return fmt.Errorf("interface %s: IPv6 default route via %s: %w", ifname, via, err)
	}
	return nil
}

// newAddr6Message is RTM_NEWADDR for an IPv6 prefix on the interface.
func newAddr6Message(index int, prefix netip.Prefix) []byte {
	addr := prefix.Addr().As16()
	payload := make([]byte, unix.SizeofIfAddrmsg)
	payload[0] = unix.AF_INET6
	payload[1] = byte(prefix.Bits())
	payload[2] = unix.IFA_F_NODAD
	payload[3] = unix.RT_SCOPE_UNIVERSE
	binary.NativeEndian.PutUint32(payload[4:], uint32(index))
	payload = append(payload, rtattr(unix.IFA_ADDRESS, addr[:])...)
	return nlmsg(unix.RTM_NEWADDR, unix.NLM_F_REQUEST|unix.NLM_F_CREATE|unix.NLM_F_EXCL|unix.NLM_F_ACK, payload)
}

// newDefaultRoute6Message is RTM_NEWROUTE replacing the IPv6 default route
// with one through the gateway on the interface.
func newDefaultRoute6Message(index int, gateway netip.Addr) []byte {
	addr := gateway.As16()
	payload := routeHeader(unix.AF_INET6)
	payload = append(payload, rtattr(unix.RTA_GATEWAY, addr[:])...)
	oif := make([]byte, 4)
	binary.NativeEndian.PutUint32(oif, uint32(index))
	payload = append(payload, rtattr(unix.RTA_OIF, oif)...)
	return nlmsg(unix.RTM_NEWROUTE, unix.NLM_F_REQUEST|unix.NLM_F_CREATE|unix.NLM_F_REPLACE|unix.NLM_F_ACK, payload)
}

// newAddrMessage is RTM_NEWADDR for an IPv4 prefix on the interface.
func newAddrMessage(index int, prefix netip.Prefix) []byte {
	addr := prefix.Addr().As4()
	payload := make([]byte, unix.SizeofIfAddrmsg)
	payload[0] = unix.AF_INET
	payload[1] = byte(prefix.Bits())
	payload[3] = unix.RT_SCOPE_UNIVERSE
	binary.NativeEndian.PutUint32(payload[4:], uint32(index))
	payload = append(payload, rtattr(unix.IFA_LOCAL, addr[:])...)
	payload = append(payload, rtattr(unix.IFA_ADDRESS, addr[:])...)
	return nlmsg(unix.RTM_NEWADDR, unix.NLM_F_REQUEST|unix.NLM_F_CREATE|unix.NLM_F_EXCL|unix.NLM_F_ACK, payload)
}

// linkUpMessage is RTM_NEWLINK setting the interface's IFF_UP.
func linkUpMessage(index int) []byte {
	payload := make([]byte, unix.SizeofIfInfomsg)
	payload[0] = unix.AF_UNSPEC
	binary.NativeEndian.PutUint32(payload[4:], uint32(index))
	binary.NativeEndian.PutUint32(payload[8:], unix.IFF_UP)
	binary.NativeEndian.PutUint32(payload[12:], unix.IFF_UP)
	return nlmsg(unix.RTM_NEWLINK, unix.NLM_F_REQUEST|unix.NLM_F_ACK, payload)
}

func rtattr(typ uint16, data []byte) []byte {
	length := unix.SizeofRtAttr + len(data)
	b := make([]byte, (length+3)&^3)
	binary.NativeEndian.PutUint16(b, uint16(length))
	binary.NativeEndian.PutUint16(b[2:], typ)
	copy(b[unix.SizeofRtAttr:], data)
	return b
}

func nlmsg(typ, flags uint16, payload []byte) []byte {
	b := make([]byte, unix.NLMSG_HDRLEN, unix.NLMSG_HDRLEN+len(payload))
	binary.NativeEndian.PutUint32(b, uint32(unix.NLMSG_HDRLEN+len(payload)))
	binary.NativeEndian.PutUint16(b[4:], typ)
	binary.NativeEndian.PutUint16(b[6:], flags)
	binary.NativeEndian.PutUint32(b[8:], 1)
	return append(b, payload...)
}

// guestRoute sends what the guest addresses to Destination through Via.
type guestRoute struct {
	Destination string `json:"destination"`
	Via         string `json:"via"`
}

// addRoutes adds each route over rtnetlink, as the cloud routes its fixed
// link-local addresses to its metadata service.
func addRoutes(routes []guestRoute) error {
	for _, r := range routes {
		destination, err := netip.ParsePrefix(r.Destination)
		if err != nil || !destination.Addr().Is4() {
			return fmt.Errorf("route %q: an IPv4 prefix is required", r.Destination)
		}
		via, err := netip.ParseAddr(r.Via)
		if err != nil || !via.Is4() {
			return fmt.Errorf("route %s via %q: an IPv4 next hop is required", r.Destination, r.Via)
		}
		if err := rtnetlink(newRouteMessage(destination.Masked(), via)); err != nil {
			return fmt.Errorf("route %s via %s: %w", destination, via, err)
		}
	}
	return nil
}

// newRouteMessage is RTM_NEWROUTE replacing the route to destination with one
// through via.
func newRouteMessage(destination netip.Prefix, via netip.Addr) []byte {
	payload := defaultRouteHeader()
	payload[1] = byte(destination.Bits())
	d, g := destination.Addr().As4(), via.As4()
	payload = append(payload, rtattr(unix.RTA_DST, d[:])...)
	payload = append(payload, rtattr(unix.RTA_GATEWAY, g[:])...)
	return nlmsg(unix.RTM_NEWROUTE, unix.NLM_F_REQUEST|unix.NLM_F_CREATE|unix.NLM_F_REPLACE|unix.NLM_F_ACK, payload)
}
