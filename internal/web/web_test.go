package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anasref3att/netledger/internal/store"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return New(st, "test", nil)
}

func do(t *testing.T, srv *Server, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestIndexServesUI(t *testing.T) {
	srv := newTestServer(t)
	rec := do(t, srv, "GET", "/", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "netledger") {
		t.Fatal("index page does not mention netledger")
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("content type = %s", ct)
	}
}

func TestStaticAssets(t *testing.T) {
	srv := newTestServer(t)
	for _, path := range []string{"/static/app.js", "/static/style.css"} {
		rec := do(t, srv, "GET", path, "")
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status = %d", path, rec.Code)
		}
		if rec.Body.Len() == 0 {
			t.Errorf("%s: empty body", path)
		}
	}
}

func TestSubnetAndHostFlow(t *testing.T) {
	srv := newTestServer(t)

	rec := do(t, srv, "POST", "/api/subnets", `{"cidr":"192.168.10.0/24","name":"LAN","vlan":10,"gateway":"192.168.10.1"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create subnet status = %d: %s", rec.Code, rec.Body.String())
	}

	rec = do(t, srv, "POST", "/api/hosts", `{"ip":"192.168.10.20","mac":"aa:bb:cc:dd:ee:01","hostname":"nas","state":"reserved"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create host status = %d: %s", rec.Code, rec.Body.String())
	}

	rec = do(t, srv, "GET", "/api/state", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("state status = %d", rec.Code)
	}
	var state stateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if len(state.Subnets) != 1 || state.Subnets[0].Used != 1 {
		t.Fatalf("subnets = %+v", state.Subnets)
	}
	if len(state.Subnets[0].NextFree) == 0 || state.Subnets[0].NextFree[0] != "192.168.10.2" {
		t.Fatalf("next free = %v, want 192.168.10.2", state.Subnets[0].NextFree)
	}
	if len(state.Hosts) != 1 || state.Hosts[0].SubnetCIDR != "192.168.10.0/24" {
		t.Fatalf("hosts = %+v", state.Hosts)
	}
	if state.Version != "test" {
		t.Fatalf("version = %q", state.Version)
	}
}

func TestErrorStatusCodes(t *testing.T) {
	srv := newTestServer(t)
	tests := []struct {
		method, path, body string
		want               int
	}{
		{"POST", "/api/subnets", `{"cidr":"nonsense"}`, http.StatusBadRequest},
		{"POST", "/api/hosts", `{"ip":"10.0.0.5"}`, http.StatusBadRequest}, // no subnet yet
		{"PUT", "/api/hosts/999", `{"ip":"10.0.0.5"}`, http.StatusNotFound},
		{"DELETE", "/api/subnets/999", "", http.StatusNotFound},
		{"POST", "/api/subnets", `{"cidr":"10.0.0.0/24","unknown_field":1}`, http.StatusBadRequest},
		{"GET", "/api/export?format=yaml", "", http.StatusBadRequest},
	}
	for _, tc := range tests {
		rec := do(t, srv, tc.method, tc.path, tc.body)
		if rec.Code != tc.want {
			t.Errorf("%s %s = %d, want %d (%s)", tc.method, tc.path, rec.Code, tc.want, rec.Body.String())
		}
	}
}

func TestExportEndpoint(t *testing.T) {
	srv := newTestServer(t)
	do(t, srv, "POST", "/api/subnets", `{"cidr":"192.168.10.0/24","name":"LAN"}`)
	do(t, srv, "POST", "/api/hosts", `{"ip":"192.168.10.20","mac":"aa:bb:cc:dd:ee:01","hostname":"nas","state":"static"}`)

	rec := do(t, srv, "GET", "/api/export?format=dnsmasq", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "dhcp-host=aa:bb:cc:dd:ee:01,192.168.10.20,nas") {
		t.Fatalf("dnsmasq export:\n%s", rec.Body.String())
	}

	rec = do(t, srv, "GET", "/api/export?format=unifi&download=1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
		t.Fatalf("content disposition = %q", cd)
	}
	if !strings.HasPrefix(rec.Body.String(), "mac,ip,name,network\n") {
		t.Fatalf("unifi export:\n%s", rec.Body.String())
	}
}

func TestSearchAndFreeEndpoints(t *testing.T) {
	srv := newTestServer(t)
	do(t, srv, "POST", "/api/subnets", `{"cidr":"10.0.0.0/29","gateway":"10.0.0.1"}`)
	do(t, srv, "POST", "/api/hosts", `{"ip":"10.0.0.2","hostname":"nas"}`)

	rec := do(t, srv, "GET", "/api/search?q=nas", "")
	var found struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &found); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if found.Count != 1 {
		t.Fatalf("search count = %d, want 1", found.Count)
	}

	rec = do(t, srv, "GET", "/api/free?subnet=10.0.0.0/29&count=2", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("free status = %d: %s", rec.Code, rec.Body.String())
	}
	var free struct {
		NextFree []string `json:"next_free"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &free); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(free.NextFree) != 2 || free.NextFree[0] != "10.0.0.3" {
		t.Fatalf("next free = %v", free.NextFree)
	}

	if rec := do(t, srv, "GET", "/api/free?subnet=nope", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown subnet status = %d", rec.Code)
	}
}

func TestUpdateAndDeleteHost(t *testing.T) {
	srv := newTestServer(t)
	do(t, srv, "POST", "/api/subnets", `{"cidr":"10.0.0.0/24"}`)
	rec := do(t, srv, "POST", "/api/hosts", `{"ip":"10.0.0.5","hostname":"old"}`)
	var created store.Host
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode: %v", err)
	}
	rec = do(t, srv, "PUT", "/api/hosts/"+itoa(created.ID), `{"ip":"10.0.0.5","hostname":"new","state":"dhcp"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("update status = %d: %s", rec.Code, rec.Body.String())
	}
	var updated store.Host
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if updated.Hostname != "new" || updated.State != store.StateDHCP {
		t.Fatalf("updated = %+v", updated)
	}
	if rec := do(t, srv, "DELETE", "/api/hosts/"+itoa(created.ID), ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d", rec.Code)
	}
}

func TestDeleteSubnetWithHostsNeedsForce(t *testing.T) {
	srv := newTestServer(t)
	rec := do(t, srv, "POST", "/api/subnets", `{"cidr":"10.0.0.0/24"}`)
	var sub store.Subnet
	if err := json.Unmarshal(rec.Body.Bytes(), &sub); err != nil {
		t.Fatalf("decode: %v", err)
	}
	do(t, srv, "POST", "/api/hosts", `{"ip":"10.0.0.5"}`)
	if rec := do(t, srv, "DELETE", "/api/subnets/"+itoa(sub.ID), ""); rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if rec := do(t, srv, "DELETE", "/api/subnets/"+itoa(sub.ID)+"?force=1", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("forced delete status = %d", rec.Code)
	}
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
