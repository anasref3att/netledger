package export

import (
	"encoding/csv"
	"strings"
	"testing"
)

func sampleHosts() []Host {
	return []Host{
		{IP: "192.168.10.20", MAC: "aa:bb:cc:dd:ee:01", Hostname: "nas", State: "static",
			Tags: []string{"storage"}, Subnet: "192.168.10.0/24", SubnetName: "LAN", VLAN: "10",
			LastSeen: "2026-12-12T10:00:00Z"},
		{IP: "192.168.10.30", MAC: "aa:bb:cc:dd:ee:02", Hostname: "printer", State: "reserved",
			Subnet: "192.168.10.0/24", SubnetName: "LAN", VLAN: "10"},
		{IP: "192.168.10.31", MAC: "aa:bb:cc:dd:ee:03", Hostname: "phone", State: "dhcp",
			Subnet: "192.168.10.0/24", SubnetName: "LAN", VLAN: "10"},
		{IP: "192.168.10.9", Hostname: "no-mac", State: "static",
			Subnet: "192.168.10.0/24", SubnetName: "LAN", VLAN: "10"},
	}
}

func TestRenderDNSMasq(t *testing.T) {
	got, err := Render(FormatDNSMasq, sampleHosts())
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := `# netledger: 2 dnsmasq dhcp-host reservation(s)
# paste into /etc/dnsmasq.d/netledger.conf
dhcp-host=aa:bb:cc:dd:ee:01,192.168.10.20,nas
dhcp-host=aa:bb:cc:dd:ee:02,192.168.10.30,printer
`
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderDNSMasqWithoutHostname(t *testing.T) {
	got, err := Render(FormatDNSMasq, []Host{{IP: "10.0.0.5", MAC: "aa:bb:cc:dd:ee:09", State: "static"}})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(got, "dhcp-host=aa:bb:cc:dd:ee:09,10.0.0.5\n") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestRenderUniFi(t *testing.T) {
	got, err := Render(FormatUniFi, sampleHosts())
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := "mac,ip,name,network\n" +
		"aa:bb:cc:dd:ee:01,192.168.10.20,nas,LAN\n" +
		"aa:bb:cc:dd:ee:02,192.168.10.30,printer,LAN\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	records, err := csv.NewReader(strings.NewReader(got)).ReadAll()
	if err != nil {
		t.Fatalf("output is not valid CSV: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("got %d CSV rows, want 3", len(records))
	}
}

func TestRenderCSV(t *testing.T) {
	got, err := Render(FormatCSV, sampleHosts())
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	records, err := csv.NewReader(strings.NewReader(got)).ReadAll()
	if err != nil {
		t.Fatalf("output is not valid CSV: %v", err)
	}
	if len(records) != 5 {
		t.Fatalf("got %d rows (header + 4 hosts), want 5", len(records))
	}
	if records[0][0] != "ip" || records[0][1] != "mac" {
		t.Fatalf("header = %v", records[0])
	}
	// Hosts are sorted by address: .9 comes before .20.
	if records[1][0] != "192.168.10.9" {
		t.Fatalf("first host = %v, want 192.168.10.9", records[1])
	}
	if records[2][7] != "storage" {
		t.Fatalf("tags column = %q, want storage", records[2][7])
	}
}

func TestRenderSortsByAddress(t *testing.T) {
	hosts := []Host{
		{IP: "192.168.10.100", State: "static"},
		{IP: "192.168.10.9", State: "static"},
		{IP: "192.168.10.20", State: "static"},
	}
	got, err := Render(FormatCSV, hosts)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if !strings.HasPrefix(lines[1], "192.168.10.9,") || !strings.HasPrefix(lines[3], "192.168.10.100,") {
		t.Fatalf("addresses not sorted numerically:\n%s", got)
	}
}

func TestRenderUnknownFormat(t *testing.T) {
	if _, err := Render("yaml", nil); err == nil {
		t.Fatal("expected an error for an unknown format")
	}
}

func TestRenderEmpty(t *testing.T) {
	for _, format := range Formats {
		got, err := Render(format, nil)
		if err != nil {
			t.Fatalf("Render(%s): %v", format, err)
		}
		if got == "" {
			t.Errorf("Render(%s) returned nothing; the header should still be there", format)
		}
	}
}
