package ipam

import (
	"errors"
	"net"
	"testing"
)

func TestIPAMAllocatesLeasesFromCIDR(t *testing.T) {
	ipam, err := NewIPAM("10.42.0.0/29", net.ParseIP("10.42.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	first, err := ipam.Reserve("first", nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := ipam.Reserve("second", nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.String() != "10.42.0.2" || second.String() != "10.42.0.3" {
		t.Fatalf("leases = %s, %s; want 10.42.0.2, 10.42.0.3", first, second)
	}
	ipam.Release(first)
	again, err := ipam.Reserve("again", nil)
	if err != nil {
		t.Fatal(err)
	}
	if again.String() != "10.42.0.2" {
		t.Fatalf("released lease was not reusable: got %s", again)
	}
}

// TestIPAMReleaseIPv6NoPanic verifies Release ignores a non-IPv4 address
// instead of panicking on the nil result of (*net.IP).To4().
func TestIPAMReleaseIPv6NoPanic(t *testing.T) {
	ipam, err := NewIPAM("10.42.0.0/29", net.ParseIP("10.42.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	ipam.Release(net.ParseIP("fe80::1"))
	ipam.Release(net.ParseIP("::1"))
}

func TestIPAMRejectsReservedAndUnusableAddresses(t *testing.T) {
	ipam, err := NewIPAM("10.42.1.0/30", net.ParseIP("10.42.1.1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ipam.Reserve("network", net.ParseIP("10.42.1.0")); err == nil {
		t.Fatal("expected network address to be rejected")
	}
	if _, err := ipam.Reserve("gateway", net.ParseIP("10.42.1.1")); !errors.Is(err, ErrAddressInUse) {
		t.Fatalf("leasing the gateway address: got %v, want ErrAddressInUse", err)
	}
	if _, err := ipam.Reserve("broadcast", net.ParseIP("10.42.1.3")); err == nil {
		t.Fatal("expected broadcast address to be rejected")
	}
	host, err := ipam.Reserve("only-host", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ipam.Reserve("second-owner", host); !errors.Is(err, ErrAddressInUse) {
		t.Fatalf("leasing %s twice: got %v, want ErrAddressInUse", host, err)
	}
	if _, err := ipam.Reserve("exhausted", nil); !errors.Is(err, ErrNoAvailableIP) {
		t.Fatalf("got %v, want ErrNoAvailableIP", err)
	}
}

func TestIPAMWithReservedKeepsEachCloudsAddresses(t *testing.T) {
	cases := []struct {
		name       string
		keep       HostReservation
		first      string
		reserved   []string
		lastUsable string
	}{
		{"Amazon VPC and Azure Virtual Network", HostReservation{First: 4, Last: 1}, "10.0.1.4",
			[]string{"10.0.1.0", "10.0.1.2", "10.0.1.3", "10.0.1.255"}, "10.0.1.254"},
		{"Google Cloud VPC", HostReservation{First: 2, Last: 2}, "10.0.1.2",
			[]string{"10.0.1.0", "10.0.1.254", "10.0.1.255"}, "10.0.1.253"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ipam, err := NewIPAMWithReserved("10.0.1.0/24", net.ParseIP("10.0.1.1"), tc.keep)
			if err != nil {
				t.Fatal(err)
			}
			got, err := ipam.Reserve("first", nil)
			if err != nil {
				t.Fatal(err)
			}
			if got.String() != tc.first {
				t.Fatalf("first dynamic lease = %s, want %s", got, tc.first)
			}
			for _, ip := range tc.reserved {
				if _, err := ipam.Reserve("static", net.ParseIP(ip)); err == nil {
					t.Fatalf("static lease of reserved %s was granted", ip)
				}
			}
			if _, err := ipam.Reserve("last", net.ParseIP(tc.lastUsable)); err != nil {
				t.Fatalf("static lease of the last usable address %s: %v", tc.lastUsable, err)
			}
		})
	}
}

func TestIPAMWithReservedExhaustsBeforeTheReservedTail(t *testing.T) {
	ipam, err := NewIPAMWithReserved("10.0.1.0/29", net.ParseIP("10.0.1.1"), HostReservation{First: 4, Last: 1})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for {
		ip, err := ipam.Reserve("x", nil)
		if errors.Is(err, ErrNoAvailableIP) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, ip.String())
	}
	if len(got) != 3 || got[0] != "10.0.1.4" || got[2] != "10.0.1.6" {
		t.Fatalf("leases = %v, want 10.0.1.4 through 10.0.1.6", got)
	}
}

func TestIPAMWithReservedRefusesToForgetNetworkOrBroadcast(t *testing.T) {
	if _, err := NewIPAMWithReserved("10.0.1.0/24", net.ParseIP("10.0.1.1"), HostReservation{First: 0, Last: 1}); err == nil {
		t.Fatal("a reservation without the network address was accepted")
	}
}

func TestRestoredAddressIsNotHandedOutAgain(t *testing.T) {
	ipam, err := NewIPAM("10.43.0.0/29", net.ParseIP("10.43.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	ipam.restore("stored", net.ParseIP("10.43.0.2").To4())
	ipam.restore("outside", net.ParseIP("10.44.0.2").To4())
	ipam.restore("gateway", net.ParseIP("10.43.0.1").To4())
	next, err := ipam.Reserve("new", nil)
	if err != nil {
		t.Fatal(err)
	}
	if next.String() != "10.43.0.3" {
		t.Fatalf("a reservation after the restore leased %s, want 10.43.0.3", next)
	}
	if _, err := ipam.Reserve("other", net.ParseIP("10.43.0.2")); !errors.Is(err, ErrAddressInUse) {
		t.Fatalf("requesting the restored address = %v, want ErrAddressInUse", err)
	}
	ipam.restore("borrower", net.ParseIP("10.43.0.2").To4())
	ipam.Release(net.ParseIP("10.43.0.2"))
	if again, err := ipam.Reserve("after", net.ParseIP("10.43.0.2")); err != nil || again.String() != "10.43.0.2" {
		t.Fatalf("the released address = %v, %v", again, err)
	}
}

func TestIPAMReserveBlockLeasesAnAlignedFreeBlock(t *testing.T) {
	ipam, err := NewIPAM("10.43.0.0/27", net.ParseIP("10.43.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ipam.Reserve("eip", net.ParseIP("10.43.0.9")); err != nil {
		t.Fatal(err)
	}
	block, err := ipam.ReserveBlock("pool-cidr", 30)
	if err != nil {
		t.Fatal(err)
	}
	// 10.43.0.0/30 holds the network address and the gateway; .9 sits in .8/30.
	if block.String() != "10.43.0.4/30" {
		t.Fatalf("block = %s, want 10.43.0.4/30", block)
	}
	if next, err := ipam.ReserveBlock("pool-cidr-2", 30); err != nil || next.String() != "10.43.0.12/30" {
		t.Fatalf("next block = %v, %v; want 10.43.0.12/30", next, err)
	}
	if _, err := ipam.Reserve("other", net.ParseIP("10.43.0.5")); !errors.Is(err, ErrAddressInUse) {
		t.Fatalf("reserving an address of the block: %v, want ErrAddressInUse", err)
	}
	if _, err := ipam.ReserveBlock("too-big", 26); err == nil {
		t.Fatal("a /26 block was leased from a /27 range")
	}
	// The broadcast address keeps the last /28 from being free.
	if _, err := ipam.ReserveBlock("full", 28); !errors.Is(err, ErrNoAvailableIP) {
		t.Fatalf("a /28 block: %v, want ErrNoAvailableIP", err)
	}
	for _, a := range []string{"10.43.0.4", "10.43.0.5", "10.43.0.6", "10.43.0.7"} {
		ipam.Release(net.ParseIP(a))
	}
	if again, err := ipam.ReserveBlock("again", 30); err != nil || again.String() != "10.43.0.4/30" {
		t.Fatalf("released block = %v, %v; want 10.43.0.4/30", again, err)
	}
}
