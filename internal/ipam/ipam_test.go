package ipam

import (
	"errors"
	"net/netip"
	"testing"
)

func mustPrefix(t *testing.T, s string) netip.Prefix {
	t.Helper()
	p, err := ParsePrefix(s)
	if err != nil {
		t.Fatalf("ParsePrefix(%q): %v", s, err)
	}
	return p
}

func mustAddr(t *testing.T, s string) netip.Addr {
	t.Helper()
	a, err := ParseAddr(s)
	if err != nil {
		t.Fatalf("ParseAddr(%q): %v", s, err)
	}
	return a
}

func TestBlockForIPv4(t *testing.T) {
	tests := []struct {
		cidr  string
		first string
		last  string
		size  uint64
	}{
		{"192.168.10.0/24", "192.168.10.1", "192.168.10.254", 254},
		{"192.168.10.0/30", "192.168.10.1", "192.168.10.2", 2},
		{"192.168.10.0/31", "192.168.10.0", "192.168.10.1", 2},
		{"192.168.10.7/32", "192.168.10.7", "192.168.10.7", 1},
		{"10.0.0.0/25", "10.0.0.1", "10.0.0.126", 126},
		{"10.0.0.0/23", "10.0.0.1", "10.0.1.254", 510},
		{"172.16.5.4/22", "172.16.4.1", "172.16.7.254", 1022},
	}
	for _, tc := range tests {
		block, err := BlockFor(mustPrefix(t, tc.cidr))
		if err != nil {
			t.Fatalf("BlockFor(%s): %v", tc.cidr, err)
		}
		if got := block.First.String(); got != tc.first {
			t.Errorf("%s first = %s, want %s", tc.cidr, got, tc.first)
		}
		if got := block.Last.String(); got != tc.last {
			t.Errorf("%s last = %s, want %s", tc.cidr, got, tc.last)
		}
		if block.Size != tc.size {
			t.Errorf("%s size = %d, want %d", tc.cidr, block.Size, tc.size)
		}
	}
}

func TestBlockForMasksUncleanPrefix(t *testing.T) {
	block, err := BlockFor(mustPrefix(t, "10.1.2.3/24"))
	if err != nil {
		t.Fatalf("BlockFor: %v", err)
	}
	if got := block.Prefix.String(); got != "10.1.2.0/24" {
		t.Fatalf("prefix = %s, want 10.1.2.0/24", got)
	}
	if got := block.First.String(); got != "10.1.2.1" {
		t.Fatalf("first = %s, want 10.1.2.1", got)
	}
}

func TestBlockForIPv6(t *testing.T) {
	block, err := BlockFor(mustPrefix(t, "2001:db8::/64"))
	if err != nil {
		t.Fatalf("BlockFor: %v", err)
	}
	if got := block.First.String(); got != "2001:db8::1" {
		t.Fatalf("first = %s, want 2001:db8::1", got)
	}
	if got := block.Last.String(); got != "2001:db8::ffff:ffff:ffff:ffff" {
		t.Fatalf("last = %s", got)
	}
	if block.Size == 0 {
		t.Fatal("size should be saturated, not zero")
	}

	single, err := BlockFor(mustPrefix(t, "2001:db8::7/128"))
	if err != nil {
		t.Fatalf("BlockFor: %v", err)
	}
	if single.Size != 1 || single.First != single.Last {
		t.Fatalf("/128 block = %+v, want a single address", single)
	}
}

func TestNextFree(t *testing.T) {
	p := mustPrefix(t, "192.168.10.0/29") // .1 .. .6 usable
	got, err := NextFree(p, nil, nil, 3)
	if err != nil {
		t.Fatalf("NextFree: %v", err)
	}
	want := []string{"192.168.10.1", "192.168.10.2", "192.168.10.3"}
	if len(got) != len(want) {
		t.Fatalf("got %d addresses, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Fatalf("address %d = %s, want %s", i, got[i], want[i])
		}
	}

	used := []netip.Addr{
		mustAddr(t, "192.168.10.1"),
		mustAddr(t, "192.168.10.2"),
		mustAddr(t, "192.168.10.4"),
	}
	got, err = NextFree(p, used, nil, 2)
	if err != nil {
		t.Fatalf("NextFree: %v", err)
	}
	if got[0].String() != "192.168.10.3" || got[1].String() != "192.168.10.5" {
		t.Fatalf("got %v, want .3 then .5", got)
	}
}

func TestNextFreeSkipsGateway(t *testing.T) {
	p := mustPrefix(t, "10.0.0.0/30") // .1 .. .2
	skip := []netip.Addr{mustAddr(t, "10.0.0.1")}
	got, err := NextFree(p, nil, skip, 1)
	if err != nil {
		t.Fatalf("NextFree: %v", err)
	}
	if got[0].String() != "10.0.0.2" {
		t.Fatalf("got %s, want 10.0.0.2", got[0])
	}
}

func TestNextFreeIgnoresOutsideAddresses(t *testing.T) {
	p := mustPrefix(t, "10.0.0.0/30")
	used := []netip.Addr{mustAddr(t, "192.168.1.1"), mustAddr(t, "10.0.0.1")}
	got, err := NextFree(p, used, nil, 1)
	if err != nil {
		t.Fatalf("NextFree: %v", err)
	}
	if got[0].String() != "10.0.0.2" {
		t.Fatalf("got %s, want 10.0.0.2", got[0])
	}
}

func TestNextFreeExhausted(t *testing.T) {
	p := mustPrefix(t, "10.0.0.0/30")
	used := []netip.Addr{mustAddr(t, "10.0.0.1"), mustAddr(t, "10.0.0.2")}
	if _, err := NextFree(p, used, nil, 1); !errors.Is(err, ErrExhausted) {
		t.Fatalf("err = %v, want ErrExhausted", err)
	}
}

func TestNextFreeLargePrefixIsCheap(t *testing.T) {
	p := mustPrefix(t, "2001:db8::/64")
	used := []netip.Addr{mustAddr(t, "2001:db8::1"), mustAddr(t, "2001:db8::2")}
	got, err := NextFree(p, used, nil, 2)
	if err != nil {
		t.Fatalf("NextFree: %v", err)
	}
	if got[0].String() != "2001:db8::3" || got[1].String() != "2001:db8::4" {
		t.Fatalf("got %v", got)
	}
}

func TestNextFreeZeroCount(t *testing.T) {
	got, err := NextFree(mustPrefix(t, "10.0.0.0/24"), nil, nil, 0)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v; want no addresses and no error", got, err)
	}
}

func TestOverlaps(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"10.0.0.0/24", "10.0.0.128/25", true},
		{"10.0.0.0/24", "10.0.1.0/24", false},
		{"10.0.0.0/16", "10.0.9.0/24", true},
		{"192.168.1.0/24", "192.168.2.0/24", false},
		{"2001:db8::/32", "2001:db8:1::/48", true},
	}
	for _, tc := range tests {
		got := Overlaps(mustPrefix(t, tc.a), mustPrefix(t, tc.b))
		if got != tc.want {
			t.Errorf("Overlaps(%s, %s) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestContains(t *testing.T) {
	p := mustPrefix(t, "10.0.0.0/24")
	if !Contains(p, mustAddr(t, "10.0.0.7")) {
		t.Fatal("10.0.0.7 should be inside 10.0.0.0/24")
	}
	if Contains(p, mustAddr(t, "10.0.1.7")) {
		t.Fatal("10.0.1.7 should be outside 10.0.0.0/24")
	}
	if Contains(p, netip.Addr{}) {
		t.Fatal("invalid address should not be contained")
	}
}

func TestNormalizeMAC(t *testing.T) {
	tests := map[string]string{
		"AA:BB:CC:DD:EE:FF":   "aa:bb:cc:dd:ee:ff",
		"aa-bb-cc-dd-ee-ff":   "aa:bb:cc:dd:ee:ff",
		"aabb.ccdd.eeff":      "aa:bb:cc:dd:ee:ff",
		"AABBCCDDEEFF":        "aa:bb:cc:dd:ee:ff",
		" aa:bb:cc:dd:ee:01 ": "aa:bb:cc:dd:ee:01",
		"":                    "",
	}
	for in, want := range tests {
		got, err := NormalizeMAC(in)
		if err != nil {
			t.Fatalf("NormalizeMAC(%q): %v", in, err)
		}
		if got != want {
			t.Errorf("NormalizeMAC(%q) = %q, want %q", in, got, want)
		}
	}
	for _, bad := range []string{"zz:bb:cc:dd:ee:ff", "aa:bb:cc:dd:ee", "aa:bb:cc:dd:ee:ff:00"} {
		if _, err := NormalizeMAC(bad); err == nil {
			t.Errorf("NormalizeMAC(%q) should fail", bad)
		}
	}
}

func TestSortAddrs(t *testing.T) {
	addrs := []netip.Addr{
		mustAddr(t, "10.0.0.10"),
		mustAddr(t, "10.0.0.2"),
		mustAddr(t, "10.0.0.1"),
	}
	SortAddrs(addrs)
	if addrs[0].String() != "10.0.0.1" || addrs[2].String() != "10.0.0.10" {
		t.Fatalf("sorted = %v", addrs)
	}
}
