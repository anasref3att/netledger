// Package web serves the embedded single page UI and its JSON API.
package web

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anasref3att/netledger/internal/export"
	"github.com/anasref3att/netledger/internal/store"
)

//go:embed static
var staticFiles embed.FS

// Server is the HTTP handler for the UI and the API.
type Server struct {
	store   *store.Store
	version string
	mux     *http.ServeMux
	logger  *log.Logger
}

// New builds the handler. Pass a nil logger to disable request logging.
func New(st *store.Store, version string, logger *log.Logger) *Server {
	s := &Server{store: st, version: version, mux: http.NewServeMux(), logger: logger}

	assets, err := fs.Sub(staticFiles, "static")
	if err != nil {
		panic(fmt.Sprintf("embed static assets: %v", err))
	}
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(assets))))

	s.mux.HandleFunc("GET /", s.handleIndex)
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("GET /api/search", s.handleSearch)
	s.mux.HandleFunc("GET /api/free", s.handleFree)
	s.mux.HandleFunc("GET /api/export", s.handleExport)
	s.mux.HandleFunc("POST /api/subnets", s.handleCreateSubnet)
	s.mux.HandleFunc("PUT /api/subnets/{id}", s.handleUpdateSubnet)
	s.mux.HandleFunc("DELETE /api/subnets/{id}", s.handleDeleteSubnet)
	s.mux.HandleFunc("POST /api/hosts", s.handleCreateHost)
	s.mux.HandleFunc("PUT /api/hosts/{id}", s.handleUpdateHost)
	s.mux.HandleFunc("DELETE /api/hosts/{id}", s.handleDeleteHost)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	s.mux.ServeHTTP(rec, r)
	if s.logger != nil {
		s.logger.Printf("%s %s %d %s", r.Method, r.URL.RequestURI(), rec.status, time.Since(start).Round(time.Millisecond))
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	page, err := staticFiles.ReadFile("static/index.html")
	if err != nil {
		http.Error(w, "the UI is missing from this build", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(page)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "version": s.version})
}

// hostView adds the subnet fields the UI needs for the host table.
type hostView struct {
	store.Host
	SubnetCIDR string `json:"subnet_cidr"`
	SubnetName string `json:"subnet_name"`
}

// subnetView adds usage numbers to a subnet row.
type subnetView struct {
	store.Subnet
	Used     int      `json:"used"`
	Usable   uint64   `json:"usable"`
	Free     uint64   `json:"free"`
	NextFree []string `json:"next_free"`
}

type stateResponse struct {
	Subnets []subnetView `json:"subnets"`
	Hosts   []hostView   `json:"hosts"`
	Stats   store.Stats  `json:"stats"`
	Version string       `json:"version"`
}

func (s *Server) buildState(r *http.Request) (stateResponse, error) {
	ctx := r.Context()
	allocs, err := s.store.Allocations(ctx, 3)
	if err != nil {
		return stateResponse{}, err
	}
	hosts, err := s.store.ListHosts(ctx)
	if err != nil {
		return stateResponse{}, err
	}
	stats, err := s.store.Stats(ctx)
	if err != nil {
		return stateResponse{}, err
	}
	byID := make(map[int64]store.Subnet, len(allocs))
	out := stateResponse{Stats: stats, Version: s.version}
	for _, a := range allocs {
		byID[a.Subnet.ID] = a.Subnet
		out.Subnets = append(out.Subnets, subnetView{
			Subnet: a.Subnet, Used: a.Used, Usable: a.Usable, Free: a.Free, NextFree: a.NextFree,
		})
	}
	out.Hosts = make([]hostView, 0, len(hosts))
	for _, h := range hosts {
		view := hostView{Host: h}
		if sub, ok := byID[h.SubnetID]; ok {
			view.SubnetCIDR = sub.CIDR
			view.SubnetName = sub.Name
		}
		out.Hosts = append(out.Hosts, view)
	}
	if out.Subnets == nil {
		out.Subnets = []subnetView{}
	}
	return out, nil
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	state, err := s.buildState(r)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	hosts, err := s.store.SearchHosts(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"hosts": hosts, "count": len(hosts)})
}

func (s *Server) handleFree(w http.ResponseWriter, r *http.Request) {
	ref := r.URL.Query().Get("subnet")
	count := 1
	if raw := r.URL.Query().Get("count"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "count must be a number from 1 to 100"})
			return
		}
		count = n
	}
	allocs, err := s.store.Allocations(r.Context(), count)
	if err != nil {
		writeError(w, err)
		return
	}
	for _, a := range allocs {
		if ref == "" || a.Subnet.CIDR == ref || fmt.Sprint(a.Subnet.ID) == ref || strings.EqualFold(a.Subnet.Name, ref) {
			writeJSON(w, http.StatusOK, map[string]any{
				"subnet": a.Subnet.CIDR, "next_free": a.NextFree, "used": a.Used, "usable": a.Usable,
			})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "no subnet matches " + ref})
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	format := q.Get("format")
	if format == "" {
		format = export.FormatCSV
	}
	hosts, err := s.store.ListHosts(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	subnets, err := s.store.ListSubnets(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	byID := make(map[int64]store.Subnet, len(subnets))
	for _, sub := range subnets {
		byID[sub.ID] = sub
	}
	filter := q.Get("subnet")
	entries := make([]export.Host, 0, len(hosts))
	for _, h := range hosts {
		sub, ok := byID[h.SubnetID]
		if !ok {
			continue
		}
		if filter != "" && sub.CIDR != filter && fmt.Sprint(sub.ID) != filter && !strings.EqualFold(sub.Name, filter) {
			continue
		}
		vlan := ""
		if sub.VLAN != nil {
			vlan = strconv.Itoa(*sub.VLAN)
		}
		lastSeen := ""
		if h.LastSeen != nil {
			lastSeen = h.LastSeen.UTC().Format(time.RFC3339)
		}
		entries = append(entries, export.Host{
			IP: h.IP, MAC: h.MAC, Hostname: h.Hostname, Owner: h.Owner, Note: h.Note,
			State: string(h.State), Tags: h.Tags, Subnet: sub.CIDR, SubnetName: sub.Name,
			VLAN: vlan, LastSeen: lastSeen,
		})
	}
	body, err := export.Render(format, entries)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if q.Get("download") != "" {
		name := "netledger-" + format + ".csv"
		if format == export.FormatDNSMasq {
			name = "netledger-dnsmasq.conf"
		}
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(body))
}

func (s *Server) handleCreateSubnet(w http.ResponseWriter, r *http.Request) {
	var in store.Subnet
	if !decodeBody(w, r, &in) {
		return
	}
	sub, err := s.store.CreateSubnet(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, sub)
}

func (s *Server) handleUpdateSubnet(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	current, err := s.store.GetSubnet(r.Context(), id)
	if err != nil {
		writeError(w, err)
		return
	}
	updated := *current
	if !decodeBody(w, r, &updated) {
		return
	}
	updated.ID = id
	sub, err := s.store.UpdateSubnet(r.Context(), updated)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sub)
}

func (s *Server) handleDeleteSubnet(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	force := r.URL.Query().Get("force") != ""
	if err := s.store.DeleteSubnet(r.Context(), id, force); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCreateHost(w http.ResponseWriter, r *http.Request) {
	var in store.Host
	if !decodeBody(w, r, &in) {
		return
	}
	host, err := s.store.CreateHost(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, host)
}

func (s *Server) handleUpdateHost(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	current, err := s.store.GetHost(r.Context(), id)
	if err != nil {
		writeError(w, err)
		return
	}
	updated := *current
	if !decodeBody(w, r, &updated) {
		return
	}
	updated.ID = id
	host, err := s.store.UpdateHost(r.Context(), updated)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, host)
}

func (s *Server) handleDeleteHost(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteHost(r.Context(), id); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id " + raw})
		return 0, false
	}
	return id, true
}

func decodeBody(w http.ResponseWriter, r *http.Request, into any) bool {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot read the request body: " + err.Error()})
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if body == nil {
		return
	}
	_ = json.NewEncoder(w).Encode(body)
}

// writeError maps store errors onto HTTP status codes.
func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, store.ErrInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, store.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, store.ErrConflict):
		status = http.StatusConflict
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
