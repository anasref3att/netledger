// Package store keeps subnets and hosts in one SQLite file.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"github.com/anasref3att/netledger/internal/ipam"
)

// Errors returned by the store. They are wrapped with detail, so callers
// should match with errors.Is.
var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
	ErrInvalid  = errors.New("invalid input")
)

// State is the allocation state of a host.
type State string

// Host states.
const (
	StateStatic   State = "static"   // manually assigned, never handed out by DHCP
	StateReserved State = "reserved" // a DHCP reservation
	StateDHCP     State = "dhcp"     // a dynamic lease the DHCP server handed out
)

// ParseState validates a state name.
func ParseState(s string) (State, error) {
	switch State(strings.ToLower(strings.TrimSpace(s))) {
	case StateStatic:
		return StateStatic, nil
	case StateReserved:
		return StateReserved, nil
	case StateDHCP:
		return StateDHCP, nil
	}
	return "", fmt.Errorf("%w: state %q must be one of static, reserved, dhcp", ErrInvalid, s)
}

// Subnet is one row of the subnet table.
type Subnet struct {
	ID          int64     `json:"id"`
	CIDR        string    `json:"cidr"`
	Name        string    `json:"name"`
	VLAN        *int      `json:"vlan"`
	Gateway     string    `json:"gateway"`
	DHCPStart   string    `json:"dhcp_start"`
	DHCPEnd     string    `json:"dhcp_end"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Host is one row of the host table.
type Host struct {
	ID        int64      `json:"id"`
	IP        string     `json:"ip"`
	MAC       string     `json:"mac"`
	Hostname  string     `json:"hostname"`
	Owner     string     `json:"owner"`
	Note      string     `json:"note"`
	Tags      []string   `json:"tags"`
	State     State      `json:"state"`
	SubnetID  int64      `json:"subnet_id"`
	LastSeen  *time.Time `json:"last_seen"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// Store is a handle on the SQLite database.
type Store struct {
	db   *sql.DB
	path string
}

const schemaVersion = 1

const schemaSQL = `
CREATE TABLE IF NOT EXISTS subnets (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	cidr        TEXT    NOT NULL UNIQUE,
	name        TEXT    NOT NULL DEFAULT '',
	vlan        INTEGER,
	gateway     TEXT    NOT NULL DEFAULT '',
	dhcp_start  TEXT    NOT NULL DEFAULT '',
	dhcp_end    TEXT    NOT NULL DEFAULT '',
	description TEXT    NOT NULL DEFAULT '',
	created_at  TEXT    NOT NULL,
	updated_at  TEXT    NOT NULL
);

CREATE TABLE IF NOT EXISTS hosts (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	ip         TEXT    NOT NULL UNIQUE,
	mac        TEXT    NOT NULL DEFAULT '',
	hostname   TEXT    NOT NULL DEFAULT '',
	owner      TEXT    NOT NULL DEFAULT '',
	note       TEXT    NOT NULL DEFAULT '',
	tags       TEXT    NOT NULL DEFAULT '',
	state      TEXT    NOT NULL DEFAULT 'static',
	subnet_id  INTEGER REFERENCES subnets(id) ON DELETE SET NULL,
	last_seen  TEXT,
	created_at TEXT    NOT NULL,
	updated_at TEXT    NOT NULL
);

CREATE INDEX IF NOT EXISTS hosts_subnet_idx ON hosts(subnet_id);
CREATE INDEX IF NOT EXISTS hosts_mac_idx ON hosts(mac);
`

// Open opens (and creates when missing) the database at path. Use ":memory:"
// for a throwaway database.
func Open(path string) (*Store, error) {
	dsn := path
	if path == ":memory:" || path == "" {
		dsn = "file:netledger-memory?mode=memory&cache=shared"
		path = ":memory:"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	// SQLite writes one statement at a time. A single connection keeps the
	// driver honest and makes ":memory:" databases shared across queries.
	db.SetMaxOpenConns(1)
	pragmas := []string{
		"PRAGMA busy_timeout = 5000",
		"PRAGMA foreign_keys = ON",
	}
	if path != ":memory:" {
		pragmas = append(pragmas, "PRAGMA journal_mode = WAL", "PRAGMA synchronous = NORMAL")
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			db.Close()
			return nil, fmt.Errorf("%s: %w", p, err)
		}
	}
	st := &Store{db: db, path: path}
	if err := st.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return st, nil
}

// Path is the database path this store was opened with.
func (s *Store) Path() string { return s.path }

// Close releases the database handle.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if version > schemaVersion {
		return fmt.Errorf("database schema version %d is newer than this build (%d)", version, schemaVersion)
	}
	if version == schemaVersion {
		return nil
	}
	if _, err := s.db.Exec(schemaSQL); err != nil {
		return fmt.Errorf("create schema: %w", err)
	}
	if _, err := s.db.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
		return fmt.Errorf("set schema version: %w", err)
	}
	return nil
}

func nowUTC() time.Time { return time.Now().UTC().Truncate(time.Second) }

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func parseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339, s)
}

// NormalizeTags splits a comma separated tag list, trims it, drops empties and
// duplicates, and keeps the original order.
func NormalizeTags(tags []string) []string {
	seen := make(map[string]struct{}, len(tags))
	out := make([]string, 0, len(tags))
	for _, raw := range tags {
		for _, tag := range strings.Split(raw, ",") {
			tag = strings.TrimSpace(tag)
			if tag == "" {
				continue
			}
			key := strings.ToLower(tag)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, tag)
		}
	}
	return out
}

func joinTags(tags []string) string { return strings.Join(NormalizeTags(tags), ",") }

func splitTags(s string) []string {
	if strings.TrimSpace(s) == "" {
		return []string{}
	}
	return strings.Split(s, ",")
}

// validateSubnet normalises and checks a subnet in place.
func validateSubnet(in *Subnet) error {
	p, err := ipam.ParsePrefix(in.CIDR)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	in.CIDR = p.String()
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)

	if in.Gateway != "" {
		gw, err := ipam.ParseAddr(in.Gateway)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		if !ipam.Contains(p, gw) {
			return fmt.Errorf("%w: gateway %s is not inside %s", ErrInvalid, gw, p)
		}
		in.Gateway = gw.String()
	}
	in.DHCPStart = strings.TrimSpace(in.DHCPStart)
	in.DHCPEnd = strings.TrimSpace(in.DHCPEnd)
	if (in.DHCPStart == "") != (in.DHCPEnd == "") {
		return fmt.Errorf("%w: a DHCP pool needs both a start and an end address", ErrInvalid)
	}
	if in.DHCPStart != "" {
		start, err := ipam.ParseAddr(in.DHCPStart)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		end, err := ipam.ParseAddr(in.DHCPEnd)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		if !ipam.Contains(p, start) || !ipam.Contains(p, end) {
			return fmt.Errorf("%w: the DHCP pool must be inside %s", ErrInvalid, p)
		}
		if end.Less(start) {
			return fmt.Errorf("%w: the DHCP pool end %s is before its start %s", ErrInvalid, end, start)
		}
		in.DHCPStart, in.DHCPEnd = start.String(), end.String()
	}
	if in.VLAN != nil && (*in.VLAN < 1 || *in.VLAN > 4094) {
		return fmt.Errorf("%w: VLAN %d is outside 1-4094", ErrInvalid, *in.VLAN)
	}
	return nil
}

func scanSubnet(sc interface{ Scan(...any) error }) (*Subnet, error) {
	var (
		sub                Subnet
		vlan               sql.NullInt64
		createdAt, updated string
	)
	err := sc.Scan(&sub.ID, &sub.CIDR, &sub.Name, &vlan, &sub.Gateway, &sub.DHCPStart,
		&sub.DHCPEnd, &sub.Description, &createdAt, &updated)
	if err != nil {
		return nil, err
	}
	if vlan.Valid {
		v := int(vlan.Int64)
		sub.VLAN = &v
	}
	sub.CreatedAt, _ = parseTime(createdAt)
	sub.UpdatedAt, _ = parseTime(updated)
	return &sub, nil
}

const subnetColumns = `id, cidr, name, vlan, gateway, dhcp_start, dhcp_end, description, created_at, updated_at`

// ListSubnets returns every subnet ordered by network address.
func (s *Store) ListSubnets(ctx context.Context) ([]Subnet, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+subnetColumns+" FROM subnets")
	if err != nil {
		return nil, fmt.Errorf("list subnets: %w", err)
	}
	defer rows.Close()
	var out []Subnet
	for rows.Next() {
		sub, err := scanSubnet(rows)
		if err != nil {
			return nil, fmt.Errorf("list subnets: %w", err)
		}
		out = append(out, *sub)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list subnets: %w", err)
	}
	sort.Slice(out, func(i, j int) bool {
		a, errA := ipam.ParsePrefix(out[i].CIDR)
		b, errB := ipam.ParsePrefix(out[j].CIDR)
		if errA != nil || errB != nil {
			return out[i].CIDR < out[j].CIDR
		}
		if a.Addr() != b.Addr() {
			return a.Addr().Less(b.Addr())
		}
		return a.Bits() < b.Bits()
	})
	return out, nil
}

// GetSubnet returns one subnet by id.
func (s *Store) GetSubnet(ctx context.Context, id int64) (*Subnet, error) {
	row := s.db.QueryRowContext(ctx, "SELECT "+subnetColumns+" FROM subnets WHERE id = ?", id)
	sub, err := scanSubnet(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: subnet %d", ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get subnet: %w", err)
	}
	return sub, nil
}

// GetSubnetByCIDR returns one subnet by CIDR.
func (s *Store) GetSubnetByCIDR(ctx context.Context, cidr string) (*Subnet, error) {
	p, err := ipam.ParsePrefix(cidr)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	row := s.db.QueryRowContext(ctx, "SELECT "+subnetColumns+" FROM subnets WHERE cidr = ?", p.String())
	sub, err := scanSubnet(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: subnet %s", ErrNotFound, p)
	}
	if err != nil {
		return nil, fmt.Errorf("get subnet: %w", err)
	}
	return sub, nil
}

// ResolveSubnet accepts an id as text or a CIDR or a subnet name and returns
// the matching subnet. A name match is exact and case insensitive.
func (s *Store) ResolveSubnet(ctx context.Context, ref string) (*Subnet, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, fmt.Errorf("%w: empty subnet reference", ErrInvalid)
	}
	if id, err := parseInt64(ref); err == nil {
		return s.GetSubnet(ctx, id)
	}
	if strings.Contains(ref, "/") {
		return s.GetSubnetByCIDR(ctx, ref)
	}
	subnets, err := s.ListSubnets(ctx)
	if err != nil {
		return nil, err
	}
	for i := range subnets {
		if strings.EqualFold(subnets[i].Name, ref) {
			return &subnets[i], nil
		}
	}
	return nil, fmt.Errorf("%w: no subnet with name %q", ErrNotFound, ref)
}

// CreateSubnet validates and inserts a subnet.
func (s *Store) CreateSubnet(ctx context.Context, in Subnet) (*Subnet, error) {
	if err := validateSubnet(&in); err != nil {
		return nil, err
	}
	now := nowUTC()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO subnets (cidr, name, vlan, gateway, dhcp_start, dhcp_end, description, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.CIDR, in.Name, vlanValue(in.VLAN), in.Gateway, in.DHCPStart, in.DHCPEnd, in.Description,
		formatTime(now), formatTime(now))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, fmt.Errorf("%w: subnet %s already exists", ErrConflict, in.CIDR)
		}
		return nil, fmt.Errorf("create subnet: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create subnet: %w", err)
	}
	return s.GetSubnet(ctx, id)
}

// UpdateSubnet validates and saves changes to an existing subnet.
func (s *Store) UpdateSubnet(ctx context.Context, in Subnet) (*Subnet, error) {
	if _, err := s.GetSubnet(ctx, in.ID); err != nil {
		return nil, err
	}
	if err := validateSubnet(&in); err != nil {
		return nil, err
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE subnets SET cidr = ?, name = ?, vlan = ?, gateway = ?, dhcp_start = ?, dhcp_end = ?,
		 description = ?, updated_at = ? WHERE id = ?`,
		in.CIDR, in.Name, vlanValue(in.VLAN), in.Gateway, in.DHCPStart, in.DHCPEnd, in.Description,
		formatTime(nowUTC()), in.ID)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, fmt.Errorf("%w: subnet %s already exists", ErrConflict, in.CIDR)
		}
		return nil, fmt.Errorf("update subnet: %w", err)
	}
	return s.GetSubnet(ctx, in.ID)
}

// DeleteSubnet removes a subnet. When it still has hosts the delete is refused
// unless force is set, in which case the hosts are removed as well.
func (s *Store) DeleteSubnet(ctx context.Context, id int64, force bool) error {
	if _, err := s.GetSubnet(ctx, id); err != nil {
		return err
	}
	var hosts int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM hosts WHERE subnet_id = ?", id).Scan(&hosts); err != nil {
		return fmt.Errorf("delete subnet: %w", err)
	}
	if hosts > 0 && !force {
		return fmt.Errorf("%w: subnet still has %d host(s); move or delete them first, or use force", ErrConflict, hosts)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("delete subnet: %w", err)
	}
	defer tx.Rollback()
	if force {
		if _, err := tx.ExecContext(ctx, "DELETE FROM hosts WHERE subnet_id = ?", id); err != nil {
			return fmt.Errorf("delete subnet hosts: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM subnets WHERE id = ?", id); err != nil {
		return fmt.Errorf("delete subnet: %w", err)
	}
	return tx.Commit()
}

func vlanValue(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

func scanHost(sc interface{ Scan(...any) error }) (*Host, error) {
	var (
		h                  Host
		subnetID           sql.NullInt64
		lastSeen           sql.NullString
		tags               string
		createdAt, updated string
	)
	err := sc.Scan(&h.ID, &h.IP, &h.MAC, &h.Hostname, &h.Owner, &h.Note, &tags, &h.State,
		&subnetID, &lastSeen, &createdAt, &updated)
	if err != nil {
		return nil, err
	}
	h.Tags = splitTags(tags)
	if subnetID.Valid {
		h.SubnetID = subnetID.Int64
	}
	if lastSeen.Valid && lastSeen.String != "" {
		if t, err := parseTime(lastSeen.String); err == nil {
			h.LastSeen = &t
		}
	}
	h.CreatedAt, _ = parseTime(createdAt)
	h.UpdatedAt, _ = parseTime(updated)
	return &h, nil
}

const hostColumns = `id, ip, mac, hostname, owner, note, tags, state, subnet_id, last_seen, created_at, updated_at`

// sortHosts orders hosts by address, IPv4 before IPv6.
func sortHosts(hosts []Host) {
	sort.Slice(hosts, func(i, j int) bool {
		a, errA := ipam.ParseAddr(hosts[i].IP)
		b, errB := ipam.ParseAddr(hosts[j].IP)
		switch {
		case errA != nil && errB != nil:
			return hosts[i].IP < hosts[j].IP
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
}

// ListHosts returns every host ordered by address.
func (s *Store) ListHosts(ctx context.Context) ([]Host, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+hostColumns+" FROM hosts")
	if err != nil {
		return nil, fmt.Errorf("list hosts: %w", err)
	}
	defer rows.Close()
	var out []Host
	for rows.Next() {
		h, err := scanHost(rows)
		if err != nil {
			return nil, fmt.Errorf("list hosts: %w", err)
		}
		out = append(out, *h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list hosts: %w", err)
	}
	sortHosts(out)
	return out, nil
}

// ListHostsInSubnet returns the hosts of one subnet ordered by address.
func (s *Store) ListHostsInSubnet(ctx context.Context, subnetID int64) ([]Host, error) {
	all, err := s.ListHosts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Host, 0, len(all))
	for _, h := range all {
		if h.SubnetID == subnetID {
			out = append(out, h)
		}
	}
	return out, nil
}

// GetHost returns one host by id.
func (s *Store) GetHost(ctx context.Context, id int64) (*Host, error) {
	row := s.db.QueryRowContext(ctx, "SELECT "+hostColumns+" FROM hosts WHERE id = ?", id)
	h, err := scanHost(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: host %d", ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get host: %w", err)
	}
	return h, nil
}

// GetHostByIP returns one host by address.
func (s *Store) GetHostByIP(ctx context.Context, ip string) (*Host, error) {
	addr, err := ipam.ParseAddr(ip)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	row := s.db.QueryRowContext(ctx, "SELECT "+hostColumns+" FROM hosts WHERE ip = ?", addr.String())
	h, err := scanHost(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: host %s", ErrNotFound, addr)
	}
	if err != nil {
		return nil, fmt.Errorf("get host: %w", err)
	}
	return h, nil
}

// prepareHost normalises a host and attaches it to the most specific subnet
// that contains its address.
func (s *Store) prepareHost(ctx context.Context, h *Host) error {
	addr, err := ipam.ParseAddr(h.IP)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	h.IP = addr.String()
	mac, err := ipam.NormalizeMAC(h.MAC)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	h.MAC = mac
	h.Hostname = strings.TrimSpace(h.Hostname)
	h.Owner = strings.TrimSpace(h.Owner)
	h.Note = strings.TrimSpace(h.Note)
	h.Tags = NormalizeTags(h.Tags)
	if h.State == "" {
		h.State = StateStatic
	}
	if _, err := ParseState(string(h.State)); err != nil {
		return err
	}
	h.State = State(strings.ToLower(string(h.State)))

	subnets, err := s.ListSubnets(ctx)
	if err != nil {
		return err
	}
	var best *Subnet
	bestBits := -1
	for i := range subnets {
		p, err := ipam.ParsePrefix(subnets[i].CIDR)
		if err != nil {
			continue
		}
		if ipam.Contains(p, addr) && p.Bits() > bestBits {
			best, bestBits = &subnets[i], p.Bits()
		}
	}
	if h.SubnetID != 0 {
		sub, err := s.GetSubnet(ctx, h.SubnetID)
		if err != nil {
			return err
		}
		p, err := ipam.ParsePrefix(sub.CIDR)
		if err != nil {
			return fmt.Errorf("%w: subnet %s has an unreadable CIDR", ErrInvalid, sub.CIDR)
		}
		if !ipam.Contains(p, addr) {
			return fmt.Errorf("%w: %s is not inside subnet %s", ErrInvalid, addr, sub.CIDR)
		}
		h.SubnetID = sub.ID
		return nil
	}
	if best == nil {
		return fmt.Errorf("%w: no subnet contains %s; add a subnet first", ErrInvalid, addr)
	}
	h.SubnetID = best.ID
	return nil
}

// CreateHost validates and inserts a host.
func (s *Store) CreateHost(ctx context.Context, in Host) (*Host, error) {
	if err := s.prepareHost(ctx, &in); err != nil {
		return nil, err
	}
	now := nowUTC()
	var lastSeen any
	if in.LastSeen != nil {
		lastSeen = formatTime(*in.LastSeen)
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO hosts (ip, mac, hostname, owner, note, tags, state, subnet_id, last_seen, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.IP, in.MAC, in.Hostname, in.Owner, in.Note, joinTags(in.Tags), string(in.State),
		in.SubnetID, lastSeen, formatTime(now), formatTime(now))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, fmt.Errorf("%w: %s already has a host entry", ErrConflict, in.IP)
		}
		return nil, fmt.Errorf("create host: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create host: %w", err)
	}
	return s.GetHost(ctx, id)
}

// UpdateHost validates and saves changes to an existing host.
func (s *Store) UpdateHost(ctx context.Context, in Host) (*Host, error) {
	if _, err := s.GetHost(ctx, in.ID); err != nil {
		return nil, err
	}
	if err := s.prepareHost(ctx, &in); err != nil {
		return nil, err
	}
	var lastSeen any
	if in.LastSeen != nil {
		lastSeen = formatTime(*in.LastSeen)
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE hosts SET ip = ?, mac = ?, hostname = ?, owner = ?, note = ?, tags = ?, state = ?,
		 subnet_id = ?, last_seen = ?, updated_at = ? WHERE id = ?`,
		in.IP, in.MAC, in.Hostname, in.Owner, in.Note, joinTags(in.Tags), string(in.State),
		in.SubnetID, lastSeen, formatTime(nowUTC()), in.ID)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, fmt.Errorf("%w: %s already has a host entry", ErrConflict, in.IP)
		}
		return nil, fmt.Errorf("update host: %w", err)
	}
	return s.GetHost(ctx, in.ID)
}

// DeleteHost removes a host.
func (s *Store) DeleteHost(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM hosts WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete host: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete host: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: host %d", ErrNotFound, id)
	}
	return nil
}

// SearchHosts matches hosts on IP prefix, MAC substring, hostname, owner, note
// and tags. An empty query returns every host.
func (s *Store) SearchHosts(ctx context.Context, query string) ([]Host, error) {
	all, err := s.ListHosts(ctx)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return all, nil
	}
	out := make([]Host, 0, len(all))
	for _, h := range all {
		haystack := strings.ToLower(strings.Join([]string{
			h.IP, h.MAC, h.Hostname, h.Owner, h.Note, strings.Join(h.Tags, " "),
		}, " "))
		if strings.Contains(haystack, q) {
			out = append(out, h)
			continue
		}
		// "aa:bb:cc" and "aabbcc" should both find a stored MAC.
		if strings.Contains(strings.ReplaceAll(h.MAC, ":", ""), strings.ReplaceAll(q, ":", "")) {
			out = append(out, h)
		}
	}
	return out, nil
}

// Allocation describes how much of a subnet is in use.
type Allocation struct {
	Subnet   Subnet   `json:"subnet"`
	Used     int      `json:"used"`
	Usable   uint64   `json:"usable"`
	Free     uint64   `json:"free"`
	NextFree []string `json:"next_free"`
}

// Allocations returns every subnet with its usage and next free addresses.
func (s *Store) Allocations(ctx context.Context, nextFreeCount int) ([]Allocation, error) {
	subnets, err := s.ListSubnets(ctx)
	if err != nil {
		return nil, err
	}
	hosts, err := s.ListHosts(ctx)
	if err != nil {
		return nil, err
	}
	bySubnet := make(map[int64][]netip.Addr, len(subnets))
	prefixes := make(map[int64]netip.Prefix, len(subnets))
	for _, sub := range subnets {
		if p, err := ipam.ParsePrefix(sub.CIDR); err == nil {
			prefixes[sub.ID] = p
		}
	}
	for _, h := range hosts {
		addr, err := ipam.ParseAddr(h.IP)
		if err != nil {
			continue
		}
		bySubnet[h.SubnetID] = append(bySubnet[h.SubnetID], addr)
		// A nested subnet's hosts also occupy addresses in the enclosing one.
		for id, p := range prefixes {
			if id != h.SubnetID && ipam.Contains(p, addr) {
				bySubnet[id] = append(bySubnet[id], addr)
			}
		}
	}
	out := make([]Allocation, 0, len(subnets))
	for _, sub := range subnets {
		alloc := Allocation{Subnet: sub, NextFree: []string{}}
		p, err := ipam.ParsePrefix(sub.CIDR)
		if err == nil {
			block, err := ipam.BlockFor(p)
			if err == nil {
				alloc.Usable = block.Size
			}
			var skip []netip.Addr
			if sub.Gateway != "" {
				if gw, err := ipam.ParseAddr(sub.Gateway); err == nil {
					skip = append(skip, gw)
				}
			}
			if free, err := ipam.NextFree(p, bySubnet[sub.ID], skip, nextFreeCount); err == nil {
				for _, a := range free {
					alloc.NextFree = append(alloc.NextFree, a.String())
				}
			}
		}
		alloc.Used = len(bySubnet[sub.ID])
		if alloc.Usable >= uint64(alloc.Used) {
			alloc.Free = alloc.Usable - uint64(alloc.Used)
		}
		out = append(out, alloc)
	}
	return out, nil
}

// Stats is the summary shown in the web UI header.
type Stats struct {
	Subnets  int `json:"subnets"`
	Hosts    int `json:"hosts"`
	Static   int `json:"static"`
	Reserved int `json:"reserved"`
	DHCP     int `json:"dhcp"`
}

// Stats counts subnets and hosts by state.
func (s *Store) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM subnets").Scan(&st.Subnets); err != nil {
		return st, fmt.Errorf("count subnets: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, "SELECT state, COUNT(*) FROM hosts GROUP BY state")
	if err != nil {
		return st, fmt.Errorf("count hosts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		var n int
		if err := rows.Scan(&state, &n); err != nil {
			return st, fmt.Errorf("count hosts: %w", err)
		}
		st.Hosts += n
		switch State(state) {
		case StateStatic:
			st.Static = n
		case StateReserved:
			st.Reserved = n
		case StateDHCP:
			st.DHCP = n
		}
	}
	if err := rows.Err(); err != nil {
		return st, fmt.Errorf("count hosts: %w", err)
	}
	return st, nil
}

// UpsertResult reports what UpsertHost did.
type UpsertResult struct {
	Host    *Host `json:"host"`
	Created bool  `json:"created"`
}

// UpsertHost inserts a host, or merges into the existing host with the same
// address. Empty fields in the incoming record never overwrite stored values.
func (s *Store) UpsertHost(ctx context.Context, in Host) (UpsertResult, error) {
	existing, err := s.GetHostByIP(ctx, in.IP)
	switch {
	case err == nil:
		merged := *existing
		if in.MAC != "" {
			merged.MAC = in.MAC
		}
		if in.Hostname != "" {
			merged.Hostname = in.Hostname
		}
		if in.Owner != "" {
			merged.Owner = in.Owner
		}
		if in.Note != "" {
			merged.Note = in.Note
		}
		if len(in.Tags) > 0 {
			merged.Tags = append(merged.Tags, in.Tags...)
		}
		if in.State != "" {
			merged.State = in.State
		}
		if in.LastSeen != nil {
			merged.LastSeen = in.LastSeen
		}
		updated, err := s.UpdateHost(ctx, merged)
		if err != nil {
			return UpsertResult{}, err
		}
		return UpsertResult{Host: updated, Created: false}, nil
	case errors.Is(err, ErrNotFound):
		created, err := s.CreateHost(ctx, in)
		if err != nil {
			return UpsertResult{}, err
		}
		return UpsertResult{Host: created, Created: true}, nil
	default:
		return UpsertResult{}, err
	}
}

func parseInt64(s string) (int64, error) {
	var n int64
	if s == "" {
		return 0, errors.New("empty")
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, errors.New("not a number")
		}
		n = n*10 + int64(r-'0')
	}
	return n, nil
}
