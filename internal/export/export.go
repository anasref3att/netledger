// Package export renders hosts in the formats people paste into other tools.
package export

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/netip"
	"sort"
	"strings"
)

// Supported export formats.
const (
	FormatCSV     = "csv"
	FormatDNSMasq = "dnsmasq"
	FormatUniFi   = "unifi"
)

// Formats lists the formats Render accepts, in the order the CLI shows them.
var Formats = []string{FormatCSV, FormatDNSMasq, FormatUniFi}

// Host is the flat view of a host the exporters work on.
type Host struct {
	IP         string
	MAC        string
	Hostname   string
	Owner      string
	Note       string
	State      string
	Tags       []string
	Subnet     string
	SubnetName string
	VLAN       string
	LastSeen   string
}

// Render renders hosts in the named format.
func Render(format string, hosts []Host) (string, error) {
	sorted := sortHosts(hosts)
	switch strings.ToLower(strings.TrimSpace(format)) {
	case FormatCSV:
		return renderCSV(sorted)
	case FormatDNSMasq:
		return renderDNSMasq(sorted), nil
	case FormatUniFi:
		return renderUniFi(sorted)
	}
	return "", fmt.Errorf("unknown export format %q, want one of %s", format, strings.Join(Formats, ", "))
}

// renderDNSMasq writes dnsmasq dhcp-host reservations. A line needs a MAC
// address, and only fixed allocations (static or reserved) are exported:
// dynamic leases belong to the DHCP server, not to a reservation file.
func renderDNSMasq(hosts []Host) string {
	var b strings.Builder
	reservations := make([]Host, 0, len(hosts))
	for _, h := range hosts {
		if h.MAC == "" || (h.State != "static" && h.State != "reserved") {
			continue
		}
		reservations = append(reservations, h)
	}
	fmt.Fprintf(&b, "# netledger: %d dnsmasq dhcp-host reservation(s)\n", len(reservations))
	b.WriteString("# paste into /etc/dnsmasq.d/netledger.conf\n")
	for _, h := range reservations {
		if h.Hostname != "" {
			fmt.Fprintf(&b, "dhcp-host=%s,%s,%s\n", h.MAC, h.IP, h.Hostname)
			continue
		}
		fmt.Fprintf(&b, "dhcp-host=%s,%s\n", h.MAC, h.IP)
	}
	return b.String()
}

// renderUniFi writes a plain CSV of DHCP reservations shaped like the client
// import UniFi controllers accept: mac,ip,name,network.
func renderUniFi(hosts []Host) (string, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write([]string{"mac", "ip", "name", "network"}); err != nil {
		return "", err
	}
	for _, h := range hosts {
		if h.MAC == "" || (h.State != "static" && h.State != "reserved") {
			continue
		}
		network := h.SubnetName
		if network == "" {
			network = h.Subnet
		}
		if err := w.Write([]string{h.MAC, h.IP, h.Hostname, network}); err != nil {
			return "", err
		}
	}
	w.Flush()
	return buf.String(), w.Error()
}

// renderCSV writes every host with every column netledger stores.
func renderCSV(hosts []Host) (string, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write([]string{"ip", "mac", "hostname", "state", "subnet", "vlan", "owner", "tags", "last_seen", "note"}); err != nil {
		return "", err
	}
	for _, h := range hosts {
		row := []string{
			h.IP, h.MAC, h.Hostname, h.State, h.Subnet, h.VLAN, h.Owner,
			strings.Join(h.Tags, ";"), h.LastSeen, h.Note,
		}
		if err := w.Write(row); err != nil {
			return "", err
		}
	}
	w.Flush()
	return buf.String(), w.Error()
}

func sortHosts(hosts []Host) []Host {
	out := make([]Host, len(hosts))
	copy(out, hosts)
	sort.SliceStable(out, func(i, j int) bool {
		a, errA := netip.ParseAddr(out[i].IP)
		b, errB := netip.ParseAddr(out[j].IP)
		switch {
		case errA != nil && errB != nil:
			return out[i].IP < out[j].IP
		case errA != nil:
			return false
		case errB != nil:
			return true
		}
		if a.Is4() != b.Is4() {
			return a.Is4()
		}
		return a.Less(b)
	})
	return out
}
