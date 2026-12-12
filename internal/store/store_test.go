package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func vlan(n int) *int { return &n }

func TestCreateSubnetValidation(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	tests := []struct {
		name string
		in   Subnet
	}{
		{"bad cidr", Subnet{CIDR: "192.168.10.0/33"}},
		{"gateway outside", Subnet{CIDR: "10.0.0.0/24", Gateway: "10.0.1.1"}},
		{"gateway not an ip", Subnet{CIDR: "10.0.0.0/24", Gateway: "router"}},
		{"half a dhcp pool", Subnet{CIDR: "10.0.0.0/24", DHCPStart: "10.0.0.100"}},
		{"dhcp pool backwards", Subnet{CIDR: "10.0.0.0/24", DHCPStart: "10.0.0.200", DHCPEnd: "10.0.0.100"}},
		{"dhcp pool outside", Subnet{CIDR: "10.0.0.0/24", DHCPStart: "10.0.0.100", DHCPEnd: "10.0.1.100"}},
		{"vlan out of range", Subnet{CIDR: "10.0.0.0/24", VLAN: vlan(5000)}},
	}
	for _, tc := range tests {
		if _, err := st.CreateSubnet(ctx, tc.in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", tc.name, err)
		}
	}
}

func TestCreateSubnetNormalizes(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	sub, err := st.CreateSubnet(ctx, Subnet{
		CIDR: "192.168.10.7/24", Name: "  LAN  ", Gateway: "192.168.10.1",
		DHCPStart: "192.168.10.100", DHCPEnd: "192.168.10.199", VLAN: vlan(10),
		Description: "main network",
	})
	if err != nil {
		t.Fatalf("CreateSubnet: %v", err)
	}
	if sub.CIDR != "192.168.10.0/24" {
		t.Errorf("cidr = %s, want 192.168.10.0/24", sub.CIDR)
	}
	if sub.Name != "LAN" {
		t.Errorf("name = %q, want LAN", sub.Name)
	}
	if sub.VLAN == nil || *sub.VLAN != 10 {
		t.Errorf("vlan = %v, want 10", sub.VLAN)
	}
	if sub.CreatedAt.IsZero() {
		t.Error("created_at should be set")
	}
}

func TestCreateSubnetNestingAndDuplicates(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if _, err := st.CreateSubnet(ctx, Subnet{CIDR: "10.0.0.0/16", Name: "site"}); err != nil {
		t.Fatalf("CreateSubnet: %v", err)
	}
	// A more specific subnet inside a bigger one is a normal homelab layout.
	if _, err := st.CreateSubnet(ctx, Subnet{CIDR: "10.0.5.0/24", Name: "iot"}); err != nil {
		t.Fatalf("nested subnet should be allowed: %v", err)
	}
	if _, err := st.CreateSubnet(ctx, Subnet{CIDR: "10.1.0.0/24"}); err != nil {
		t.Fatalf("neighbouring subnet should be allowed: %v", err)
	}
	if _, err := st.CreateSubnet(ctx, Subnet{CIDR: "10.0.5.9/24"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate cidr err = %v, want ErrConflict", err)
	}
}

func TestCreateHostAssignsSubnet(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	big, err := st.CreateSubnet(ctx, Subnet{CIDR: "10.0.0.0/16", Name: "core"})
	if err != nil {
		t.Fatalf("CreateSubnet: %v", err)
	}
	small, err := st.CreateSubnet(ctx, Subnet{CIDR: "10.0.5.0/24", Name: "iot"})
	if err != nil {
		t.Fatalf("CreateSubnet: %v", err)
	}
	host, err := st.CreateHost(ctx, Host{IP: "10.0.5.20", Hostname: "thermostat", MAC: "AA-BB-CC-00-11-22"})
	if err != nil {
		t.Fatalf("CreateHost: %v", err)
	}
	if host.SubnetID != small.ID {
		t.Errorf("subnet = %d, want the more specific %d (core is %d)", host.SubnetID, small.ID, big.ID)
	}
	if host.MAC != "aa:bb:cc:00:11:22" {
		t.Errorf("mac = %s, want lowercase colon form", host.MAC)
	}
	if host.State != StateStatic {
		t.Errorf("state = %s, want static by default", host.State)
	}

	other, err := st.CreateHost(ctx, Host{IP: "10.0.9.20"})
	if err != nil {
		t.Fatalf("CreateHost: %v", err)
	}
	if other.SubnetID != big.ID {
		t.Errorf("subnet = %d, want %d", other.SubnetID, big.ID)
	}
}

func TestCreateHostRejectsBadInput(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if _, err := st.CreateSubnet(ctx, Subnet{CIDR: "10.0.0.0/24"}); err != nil {
		t.Fatalf("CreateSubnet: %v", err)
	}
	tests := []struct {
		name string
		in   Host
		want error
	}{
		{"bad ip", Host{IP: "10.0.0.300"}, ErrInvalid},
		{"bad mac", Host{IP: "10.0.0.5", MAC: "zz:zz"}, ErrInvalid},
		{"bad state", Host{IP: "10.0.0.5", State: "floating"}, ErrInvalid},
		{"outside every subnet", Host{IP: "192.168.1.5"}, ErrInvalid},
	}
	for _, tc := range tests {
		if _, err := st.CreateHost(ctx, tc.in); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
	if _, err := st.CreateHost(ctx, Host{IP: "10.0.0.5"}); err != nil {
		t.Fatalf("CreateHost: %v", err)
	}
	if _, err := st.CreateHost(ctx, Host{IP: "10.0.0.5", Hostname: "dupe"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate ip err = %v, want ErrConflict", err)
	}
}

func TestUpdateAndDeleteHost(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if _, err := st.CreateSubnet(ctx, Subnet{CIDR: "10.0.0.0/24"}); err != nil {
		t.Fatalf("CreateSubnet: %v", err)
	}
	host, err := st.CreateHost(ctx, Host{IP: "10.0.0.5", Hostname: "old", Tags: []string{"a", "A", " b "}})
	if err != nil {
		t.Fatalf("CreateHost: %v", err)
	}
	if len(host.Tags) != 2 || host.Tags[0] != "a" || host.Tags[1] != "b" {
		t.Fatalf("tags = %v, want [a b] deduplicated", host.Tags)
	}
	seen := time.Now().UTC().Truncate(time.Second)
	host.Hostname = "new"
	host.State = StateReserved
	host.LastSeen = &seen
	updated, err := st.UpdateHost(ctx, *host)
	if err != nil {
		t.Fatalf("UpdateHost: %v", err)
	}
	if updated.Hostname != "new" || updated.State != StateReserved {
		t.Fatalf("updated = %+v", updated)
	}
	if updated.LastSeen == nil || !updated.LastSeen.Equal(seen) {
		t.Fatalf("last_seen = %v, want %v", updated.LastSeen, seen)
	}
	if err := st.DeleteHost(ctx, host.ID); err != nil {
		t.Fatalf("DeleteHost: %v", err)
	}
	if _, err := st.GetHost(ctx, host.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if err := st.DeleteHost(ctx, host.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete err = %v, want ErrNotFound", err)
	}
}

func TestDeleteSubnetNeedsForce(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	sub, err := st.CreateSubnet(ctx, Subnet{CIDR: "10.0.0.0/24"})
	if err != nil {
		t.Fatalf("CreateSubnet: %v", err)
	}
	if _, err := st.CreateHost(ctx, Host{IP: "10.0.0.5"}); err != nil {
		t.Fatalf("CreateHost: %v", err)
	}
	if err := st.DeleteSubnet(ctx, sub.ID, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	if err := st.DeleteSubnet(ctx, sub.ID, true); err != nil {
		t.Fatalf("forced delete: %v", err)
	}
	hosts, err := st.ListHosts(ctx)
	if err != nil {
		t.Fatalf("ListHosts: %v", err)
	}
	if len(hosts) != 0 {
		t.Fatalf("hosts left behind: %+v", hosts)
	}
}

func TestAllocations(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	sub, err := st.CreateSubnet(ctx, Subnet{CIDR: "192.168.10.0/29", Gateway: "192.168.10.1"})
	if err != nil {
		t.Fatalf("CreateSubnet: %v", err)
	}
	for _, ip := range []string{"192.168.10.1", "192.168.10.2", "192.168.10.3"} {
		if _, err := st.CreateHost(ctx, Host{IP: ip}); err != nil {
			t.Fatalf("CreateHost %s: %v", ip, err)
		}
	}
	allocs, err := st.Allocations(ctx, 2)
	if err != nil {
		t.Fatalf("Allocations: %v", err)
	}
	if len(allocs) != 1 {
		t.Fatalf("got %d allocations", len(allocs))
	}
	a := allocs[0]
	if a.Subnet.ID != sub.ID || a.Used != 3 || a.Usable != 6 || a.Free != 3 {
		t.Fatalf("allocation = %+v", a)
	}
	// .1 is the gateway and .2/.3 are taken, so the first free pair is .4/.5.
	if len(a.NextFree) != 2 || a.NextFree[0] != "192.168.10.4" || a.NextFree[1] != "192.168.10.5" {
		t.Fatalf("next free = %v, want [192.168.10.4 192.168.10.5]", a.NextFree)
	}
}

func TestSearchHosts(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if _, err := st.CreateSubnet(ctx, Subnet{CIDR: "10.0.0.0/24"}); err != nil {
		t.Fatalf("CreateSubnet: %v", err)
	}
	if _, err := st.CreateHost(ctx, Host{IP: "10.0.0.10", Hostname: "nas-01", MAC: "aa:bb:cc:dd:ee:01", Tags: []string{"storage"}}); err != nil {
		t.Fatalf("CreateHost: %v", err)
	}
	if _, err := st.CreateHost(ctx, Host{IP: "10.0.0.11", Hostname: "printer", MAC: "aa:bb:cc:dd:ee:02", Owner: "Anas"}); err != nil {
		t.Fatalf("CreateHost: %v", err)
	}
	tests := map[string]int{
		"nas":           2, // matches nas-01 and the owner name Anas
		"nas-01":        1,
		"10.0.0.1":      2,
		"aa:bb:cc:dd:e": 2,
		"aabbccddee02":  1,
		"anas":          1,
		"storage":       1,
		"nothing":       0,
		"":              2,
	}
	for q, want := range tests {
		got, err := st.SearchHosts(ctx, q)
		if err != nil {
			t.Fatalf("SearchHosts(%q): %v", q, err)
		}
		if len(got) != want {
			t.Errorf("SearchHosts(%q) = %d hosts, want %d", q, len(got), want)
		}
	}
}

func TestUpsertHost(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if _, err := st.CreateSubnet(ctx, Subnet{CIDR: "10.0.0.0/24"}); err != nil {
		t.Fatalf("CreateSubnet: %v", err)
	}
	seen := time.Now().UTC().Truncate(time.Second)
	first, err := st.UpsertHost(ctx, Host{IP: "10.0.0.50", MAC: "aa:bb:cc:dd:ee:03", Hostname: "laptop", LastSeen: &seen})
	if err != nil {
		t.Fatalf("UpsertHost: %v", err)
	}
	if !first.Created {
		t.Fatal("first upsert should create")
	}
	second, err := st.UpsertHost(ctx, Host{IP: "10.0.0.50", MAC: "aa:bb:cc:dd:ee:03", Note: "from neighbour table"})
	if err != nil {
		t.Fatalf("UpsertHost: %v", err)
	}
	if second.Created {
		t.Fatal("second upsert should update")
	}
	if second.Host.Hostname != "laptop" {
		t.Errorf("hostname = %q, an empty value should not overwrite it", second.Host.Hostname)
	}
	if second.Host.Note != "from neighbour table" {
		t.Errorf("note = %q", second.Host.Note)
	}
}

func TestStats(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if _, err := st.CreateSubnet(ctx, Subnet{CIDR: "10.0.0.0/24"}); err != nil {
		t.Fatalf("CreateSubnet: %v", err)
	}
	for _, h := range []Host{
		{IP: "10.0.0.1", State: StateStatic},
		{IP: "10.0.0.2", State: StateReserved},
		{IP: "10.0.0.3", State: StateDHCP},
		{IP: "10.0.0.4", State: StateDHCP},
	} {
		if _, err := st.CreateHost(ctx, h); err != nil {
			t.Fatalf("CreateHost: %v", err)
		}
	}
	stats, err := st.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	want := Stats{Subnets: 1, Hosts: 4, Static: 1, Reserved: 1, DHCP: 2}
	if stats != want {
		t.Fatalf("stats = %+v, want %+v", stats, want)
	}
}

func TestResolveSubnet(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	sub, err := st.CreateSubnet(ctx, Subnet{CIDR: "10.0.0.0/24", Name: "LAN"})
	if err != nil {
		t.Fatalf("CreateSubnet: %v", err)
	}
	for _, ref := range []string{"1", "10.0.0.0/24", "lan"} {
		got, err := st.ResolveSubnet(ctx, ref)
		if err != nil {
			t.Fatalf("ResolveSubnet(%q): %v", ref, err)
		}
		if got.ID != sub.ID {
			t.Errorf("ResolveSubnet(%q) = %d, want %d", ref, got.ID, sub.ID)
		}
	}
	if _, err := st.ResolveSubnet(ctx, "wan"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestOpenReusesExistingDatabase(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/netledger.db"
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := st.CreateSubnet(context.Background(), Subnet{CIDR: "10.0.0.0/24"}); err != nil {
		t.Fatalf("CreateSubnet: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	again, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer again.Close()
	subnets, err := again.ListSubnets(context.Background())
	if err != nil {
		t.Fatalf("ListSubnets: %v", err)
	}
	if len(subnets) != 1 {
		t.Fatalf("got %d subnets after reopening, want 1", len(subnets))
	}
}
