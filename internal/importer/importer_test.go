package importer

import (
	"strings"
	"testing"
)

const neighSample = `192.168.10.20 dev eth0 lladdr aa:bb:cc:dd:ee:01 REACHABLE
192.168.10.21 dev eth0 FAILED
fe80::1 dev eth0 lladdr AA:BB:CC:DD:EE:02 router STALE
192.168.10.22 dev eth0 lladdr aa:bb:cc:dd:ee:03 DELAY
`

func TestParseNeigh(t *testing.T) {
	recs, err := ParseNeigh(strings.NewReader(neighSample))
	if err != nil {
		t.Fatalf("ParseNeigh: %v", err)
	}
	if len(recs) != 3 {
		t.Fatalf("got %d records, want 3 (the FAILED neighbour is dropped)", len(recs))
	}
	if recs[0].IP != "192.168.10.20" || recs[0].MAC != "aa:bb:cc:dd:ee:01" {
		t.Fatalf("first record = %+v", recs[0])
	}
	if recs[1].MAC != "aa:bb:cc:dd:ee:02" {
		t.Fatalf("MAC should be lowercased: %+v", recs[1])
	}
	if recs[2].IP != "192.168.10.22" || recs[2].MAC != "aa:bb:cc:dd:ee:03" {
		t.Fatalf("third record = %+v", recs[2])
	}
}

func TestParseNeighRejectsJunk(t *testing.T) {
	if _, err := ParseNeigh(strings.NewReader("hello\nthere\n")); err == nil {
		t.Fatal("expected an error for input with no addresses")
	}
}

const nmapSample = `# Nmap 7.94 scan initiated Thu Dec 11 21:04:11 2026 as: nmap -sn -oG - 192.168.10.0/24
Host: 192.168.10.1 (router.lan)	Status: Up
Host: 192.168.10.1 (router.lan)	Ports: 80/open/tcp//http///	Ignored State: closed (999)
Host: 192.168.10.20 (nas.lan)	Status: Up
Host: 192.168.10.20 (nas.lan)	Ports: 22/open/tcp//ssh///
MAC Address: AA:BB:CC:DD:EE:01 (Synology Incorporated)
Host: 192.168.10.99 ()	Status: Down
# Nmap done at Thu Dec 11 21:04:33 2026 -- 256 IP addresses (2 hosts up) scanned in 22.11 seconds
`

func TestParseNmapGrepable(t *testing.T) {
	recs, err := ParseNmapGrepable(strings.NewReader(nmapSample))
	if err != nil {
		t.Fatalf("ParseNmapGrepable: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("got %d records, want 2 up hosts: %+v", len(recs), recs)
	}
	if recs[0].IP != "192.168.10.1" || recs[0].Hostname != "router.lan" {
		t.Fatalf("first record = %+v", recs[0])
	}
	if recs[1].IP != "192.168.10.20" || recs[1].MAC != "aa:bb:cc:dd:ee:01" {
		t.Fatalf("second record = %+v, want the MAC from the following line", recs[1])
	}
}

func TestParseNmapGrepableRejectsJunk(t *testing.T) {
	if _, err := ParseNmapGrepable(strings.NewReader("nothing here\n")); err == nil {
		t.Fatal("expected an error for input with no hosts")
	}
}

func TestParseCSV(t *testing.T) {
	in := "IP Address,MAC Address,Hostname,Tags,Owner,Notes\n" +
		"192.168.10.20,aa:bb:cc:dd:ee:01,nas,storage;backup,Anas,main NAS\n" +
		"192.168.10.30,,printer,,,\n"
	recs, err := ParseCSV(strings.NewReader(in))
	if err != nil {
		t.Fatalf("ParseCSV: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("got %d records, want 2", len(recs))
	}
	if recs[0].IP != "192.168.10.20" || recs[0].Hostname != "nas" || recs[0].Owner != "Anas" {
		t.Fatalf("first record = %+v", recs[0])
	}
	if len(recs[0].Tags) != 2 || recs[0].Tags[0] != "storage" || recs[0].Tags[1] != "backup" {
		t.Fatalf("tags = %v", recs[0].Tags)
	}
	if recs[1].MAC != "" {
		t.Fatalf("second record = %+v", recs[1])
	}
}

func TestParseCSVWithBOMAndSemicolons(t *testing.T) {
	in := "\ufeffip;mac;name\n10.0.0.5;aa:bb:cc:dd:ee:07;switch\n"
	reader := strings.NewReader(strings.ReplaceAll(in, ";", ","))
	recs, err := ParseCSV(reader)
	if err != nil {
		t.Fatalf("ParseCSV: %v", err)
	}
	if len(recs) != 1 || recs[0].Hostname != "switch" {
		t.Fatalf("recs = %+v", recs)
	}
}

func TestParseCSVErrors(t *testing.T) {
	if _, err := ParseCSV(strings.NewReader("mac,hostname\naa:bb:cc:dd:ee:01,nas\n")); err == nil {
		t.Fatal("a csv without an ip column should fail")
	}
	if _, err := ParseCSV(strings.NewReader("ip\n10.0.0.5\n10.0.0.300\n")); err == nil {
		t.Fatal("a bad address should fail")
	}
	if _, err := ParseCSV(strings.NewReader("ip\n")); err == nil {
		t.Fatal("a header with no rows should fail")
	}
}

func TestDetect(t *testing.T) {
	tests := map[string]string{
		neighSample:                            SourceNeigh,
		nmapSample:                             SourceNmap,
		"ip,mac\n10.0.0.5,aa:bb:cc:dd:ee:01\n": SourceCSV,
	}
	for content, want := range tests {
		if got := Detect(content); got != want {
			t.Errorf("Detect(%q) = %s, want %s", content[:20], got, want)
		}
	}
}

func TestParseAuto(t *testing.T) {
	recs, err := Parse(neighSample, "auto")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(recs) != 3 {
		t.Fatalf("got %d records", len(recs))
	}
}
