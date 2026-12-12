// Package importer reads host lists from the places homelab people already have
// them: a CSV, the kernel neighbour table, and nmap's grepable output.
package importer

import (
	"encoding/csv"
	"fmt"
	"io"
	"net/netip"
	"strings"
)

// Record is one imported host. Empty fields are left alone by the store.
type Record struct {
	IP       string
	MAC      string
	Hostname string
	Owner    string
	Note     string
	Tags     []string
	State    string
}

// Source names the input formats.
const (
	SourceCSV   = "csv"
	SourceNeigh = "neigh"
	SourceNmap  = "nmap"
)

// Detect guesses the input format from its content.
func Detect(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.ToLower(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(line, "host: "), strings.HasPrefix(line, "mac address: "):
			return SourceNmap
		case strings.Contains(line, "lladdr"):
			return SourceNeigh
		}
	}
	return SourceCSV
}

// Parse reads records in the named format.
func Parse(content string, format string) ([]Record, error) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "auto":
		return Parse(content, Detect(content))
	case SourceNeigh:
		return ParseNeigh(strings.NewReader(content))
	case SourceNmap:
		return ParseNmapGrepable(strings.NewReader(content))
	case SourceCSV:
		return ParseCSV(strings.NewReader(content))
	}
	return nil, fmt.Errorf("unknown import format %q, want csv, neigh or nmap", format)
}

// ParseNeigh reads `ip neigh` output, for example:
//
//	192.168.10.20 dev eth0 lladdr aa:bb:cc:dd:ee:01 REACHABLE
//	fe80::1 dev eth0 lladdr aa:bb:cc:dd:ee:02 router STALE
//
// Lines without an address are skipped, and so are neighbours that never
// answered (FAILED or INCOMPLETE): those are not devices worth recording.
func ParseNeigh(r io.Reader) ([]Record, error) {
	content, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read neighbour table: %w", err)
	}
	var out []Record
	for _, line := range strings.Split(string(content), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		addr, err := netip.ParseAddr(strings.TrimSpace(fields[0]))
		if err != nil {
			continue
		}
		rec := Record{IP: addr.Unmap().String()}
		unreachable := false
		for i := 1; i < len(fields); i++ {
			switch fields[i] {
			case "lladdr":
				if i+1 < len(fields) {
					rec.MAC = strings.ToLower(fields[i+1])
				}
			case "FAILED", "INCOMPLETE":
				// The neighbour never answered, so there is nothing to record.
				unreachable = true
			}
		}
		if unreachable {
			continue
		}
		out = append(out, rec)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no addresses found in the neighbour table")
	}
	return out, nil
}

// ParseNmapGrepable reads `nmap -oG` output. MAC addresses appear on their own
// line after the host they belong to, which is how they are matched up here.
func ParseNmapGrepable(r io.Reader) ([]Record, error) {
	content, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read nmap output: %w", err)
	}
	var (
		out     []Record
		index   = map[string]int{}
		current = -1
	)
	for _, line := range strings.Split(string(content), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "Host: ") || strings.HasPrefix(line, "host: ") {
			rest := line[len("Host: "):]
			parts := strings.SplitN(rest, "\t", 2)
			head := strings.TrimSpace(parts[0])
			addrText := head
			hostname := ""
			if open := strings.Index(head, "("); open >= 0 {
				addrText = strings.TrimSpace(head[:open])
				if close := strings.Index(head[open:], ")"); close > 0 {
					hostname = strings.TrimSpace(head[open+1 : open+close])
				}
			}
			addr, err := netip.ParseAddr(addrText)
			if err != nil {
				current = -1
				continue
			}
			status := ""
			if len(parts) == 2 {
				for _, field := range strings.Split(parts[1], "\t") {
					if strings.HasPrefix(field, "Status: ") {
						status = strings.TrimSpace(strings.TrimPrefix(field, "Status: "))
					}
				}
			}
			if status != "" && !strings.EqualFold(status, "Up") {
				current = -1
				continue
			}
			key := addr.Unmap().String()
			// Grepable output repeats a host on a second line for its ports,
			// so the same address is merged instead of listed twice.
			if idx, ok := index[key]; ok {
				if hostname != "" {
					out[idx].Hostname = hostname
				}
				current = idx
				continue
			}
			out = append(out, Record{IP: key, Hostname: hostname})
			index[key] = len(out) - 1
			current = len(out) - 1
			continue
		}
		if strings.HasPrefix(line, "MAC Address: ") && current >= 0 {
			rest := strings.TrimPrefix(line, "MAC Address: ")
			mac := rest
			if space := strings.Index(rest, " "); space > 0 {
				mac = rest[:space]
			}
			out[current].MAC = strings.ToLower(strings.TrimSpace(mac))
			continue
		}
		if strings.HasPrefix(line, "Nmap scan report for ") {
			current = -1
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no hosts found in the nmap output")
	}
	return out, nil
}

// csvAliases maps accepted column names to the field they fill.
var csvAliases = map[string]string{
	"ip": "ip", "address": "ip", "ip_address": "ip", "ipaddress": "ip",
	"mac": "mac", "mac_address": "mac", "macaddress": "mac", "hw": "mac",
	"hostname": "hostname", "host": "hostname", "name": "hostname", "device": "hostname",
	"owner": "owner", "user": "owner", "assigned_to": "owner",
	"note": "note", "notes": "note", "description": "note", "comment": "note",
	"tags": "tags", "tag": "tags",
	"state": "state", "status": "state", "type": "state",
}

// ParseCSV reads a CSV with a header row. The only required column is an IP
// address; comma, semicolon and tab separated files all work.
func ParseCSV(r io.Reader) ([]Record, error) {
	reader := csv.NewReader(r)
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	reader.TrimLeadingSpace = true
	rows, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("read csv: %w", err)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("the csv is empty")
	}
	header := make([]string, len(rows[0]))
	for i, cell := range rows[0] {
		cell = strings.TrimPrefix(strings.TrimSpace(cell), "\ufeff")
		header[i] = csvAliases[strings.ToLower(strings.ReplaceAll(cell, " ", "_"))]
	}
	hasIP := false
	for _, h := range header {
		if h == "ip" {
			hasIP = true
		}
	}
	if !hasIP {
		return nil, fmt.Errorf("the csv has no ip column (found %q)", strings.Join(rows[0], ", "))
	}
	var out []Record
	for lineNo, row := range rows[1:] {
		if len(strings.TrimSpace(strings.Join(row, ""))) == 0 {
			continue
		}
		rec := Record{}
		for i, cell := range row {
			if i >= len(header) {
				break
			}
			value := strings.TrimSpace(cell)
			switch header[i] {
			case "ip":
				rec.IP = value
			case "mac":
				rec.MAC = value
			case "hostname":
				rec.Hostname = value
			case "owner":
				rec.Owner = value
			case "note":
				rec.Note = value
			case "tags":
				rec.Tags = strings.FieldsFunc(value, func(r rune) bool { return r == ';' || r == '|' || r == ',' })
			case "state":
				rec.State = strings.ToLower(value)
			}
		}
		addr, err := netip.ParseAddr(rec.IP)
		if err != nil {
			return nil, fmt.Errorf("row %d: %q is not an IP address", lineNo+2, rec.IP)
		}
		rec.IP = addr.Unmap().String()
		out = append(out, rec)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the csv has a header but no rows")
	}
	return out, nil
}
