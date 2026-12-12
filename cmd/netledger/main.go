// Command netledger is a small IP address ledger for homelabs.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/anasref3att/netledger/internal/export"
	"github.com/anasref3att/netledger/internal/importer"
	"github.com/anasref3att/netledger/internal/ipam"
	"github.com/anasref3att/netledger/internal/store"
	"github.com/anasref3att/netledger/internal/web"
)

// version is stamped at build time: -ldflags "-X main.version=1.0.0".
var version = "dev"

const usage = `netledger keeps a small IP ledger in one file: subnets, the hosts on them,
and the next free address.

Usage:
  netledger <command> [flags]

Commands:
  serve     start the web UI and API
  add       add a host, or a subnet when --cidr is given
  free      print the next free address in a subnet
  export    print hosts as dnsmasq, unifi or csv
  import    import hosts from a CSV file
  scan      fill in MACs from "ip neigh" or nmap output
  list      list subnets or hosts
  rm        delete a host or a subnet
  version   print the version

Every command accepts --db, the SQLite file to use (default ./netledger.db, or
$NETLEDGER_DB).

Examples:
  netledger serve --addr :8080
  netledger add subnet --cidr 192.168.10.0/24 --name LAN --vlan 10 --gateway 192.168.10.1
  netledger add --ip 192.168.10.20 --mac aa:bb:cc:dd:ee:ff --hostname nas --state reserved
  netledger free --subnet LAN --count 3
  netledger export --format dnsmasq
  netledger scan --neigh neigh.txt
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, "netledger: "+err.Error())
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	command, rest := args[0], args[1:]
	switch command {
	case "serve":
		return runServe(rest)
	case "add":
		return runAdd(rest)
	case "free":
		return runFree(rest)
	case "export":
		return runExport(rest)
	case "import":
		return runImport(rest)
	case "scan":
		return runScan(rest)
	case "list", "ls":
		return runList(rest)
	case "rm", "delete":
		return runRemove(rest)
	case "version", "--version", "-v":
		fmt.Printf("netledger %s\n", version)
		return nil
	case "help", "--help", "-h":
		fmt.Print(usage)
		return nil
	}
	return fmt.Errorf("unknown command %q; run netledger help", command)
}

func defaultDB() string {
	if path := os.Getenv("NETLEDGER_DB"); path != "" {
		return path
	}
	return "netledger.db"
}

func openStore(path string) (*store.Store, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create %s: %w", dir, err)
		}
	}
	return store.Open(path)
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	dbPath := fs.String("db", defaultDB(), "SQLite database file")
	addr := fs.String("addr", ":8080", "address to listen on")
	quiet := fs.Bool("quiet", false, "do not log every request")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, err := openStore(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	var logger *log.Logger
	if !*quiet {
		logger = log.New(os.Stdout, "", log.Ltime)
	}
	srv := &http.Server{
		Addr:              *addr,
		Handler:           web.New(st, version, logger),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	url := "http://localhost" + *addr
	if host, port, err := net.SplitHostPort(*addr); err == nil && host != "" && host != "0.0.0.0" {
		url = "http://" + net.JoinHostPort(host, port)
	}
	errs := make(chan error, 1)
	go func() {
		log.Printf("netledger %s on %s (database %s)", version, url, st.Path())
		errs <- srv.ListenAndServe()
	}()

	select {
	case err := <-errs:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		fmt.Println("\nshutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}

func runAdd(args []string) error {
	kind := "host"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		kind, args = args[0], args[1:]
	}
	switch kind {
	case "host":
		return runAddHost(args)
	case "subnet":
		return runAddSubnet(args)
	}
	return fmt.Errorf("add takes \"host\" or \"subnet\", not %q", kind)
}

func runAddHost(args []string) error {
	fs := flag.NewFlagSet("add host", flag.ContinueOnError)
	dbPath := fs.String("db", defaultDB(), "SQLite database file")
	ip := fs.String("ip", "", "IP address (required)")
	mac := fs.String("mac", "", "MAC address")
	hostname := fs.String("hostname", "", "hostname")
	owner := fs.String("owner", "", "owner or note about who uses it")
	note := fs.String("note", "", "free form note")
	tags := fs.String("tags", "", "comma separated tags")
	state := fs.String("state", "static", "static, reserved or dhcp")
	subnetRef := fs.String("subnet", "", "subnet id, CIDR or name (default: the most specific match)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *ip == "" {
		return errors.New("add needs --ip (or use \"add subnet --cidr ...\")")
	}
	st, err := openStore(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	host := store.Host{
		IP: *ip, MAC: *mac, Hostname: *hostname, Owner: *owner, Note: *note,
		Tags: splitList(*tags), State: store.State(*state),
	}
	if *subnetRef != "" {
		sub, err := st.ResolveSubnet(context.Background(), *subnetRef)
		if err != nil {
			return err
		}
		host.SubnetID = sub.ID
	}
	created, err := st.CreateHost(context.Background(), host)
	if err != nil {
		return err
	}
	fmt.Printf("added %s", created.IP)
	if created.Hostname != "" {
		fmt.Printf(" (%s)", created.Hostname)
	}
	fmt.Printf(" as %s\n", created.State)
	return nil
}

func runAddSubnet(args []string) error {
	fs := flag.NewFlagSet("add subnet", flag.ContinueOnError)
	dbPath := fs.String("db", defaultDB(), "SQLite database file")
	cidr := fs.String("cidr", "", "CIDR, for example 192.168.10.0/24 (required)")
	name := fs.String("name", "", "short name, for example LAN")
	vlan := fs.Int("vlan", 0, "VLAN id")
	gateway := fs.String("gateway", "", "gateway address")
	dhcpStart := fs.String("dhcp-start", "", "first address of the DHCP pool")
	dhcpEnd := fs.String("dhcp-end", "", "last address of the DHCP pool")
	description := fs.String("description", "", "what lives on this network")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *cidr == "" {
		return errors.New("add subnet needs --cidr")
	}
	st, err := openStore(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	sub := store.Subnet{
		CIDR: *cidr, Name: *name, Gateway: *gateway,
		DHCPStart: *dhcpStart, DHCPEnd: *dhcpEnd, Description: *description,
	}
	if *vlan > 0 {
		v := *vlan
		sub.VLAN = &v
	}
	created, err := st.CreateSubnet(context.Background(), sub)
	if err != nil {
		return err
	}
	block, blockErr := ipam.BlockFor(mustPrefix(created.CIDR))
	if blockErr == nil {
		fmt.Printf("added %s (%d usable addresses)\n", created.CIDR, block.Size)
		return nil
	}
	fmt.Printf("added %s\n", created.CIDR)
	return nil
}

func runFree(args []string) error {
	fs := flag.NewFlagSet("free", flag.ContinueOnError)
	dbPath := fs.String("db", defaultDB(), "SQLite database file")
	subnetRef := fs.String("subnet", "", "subnet id, CIDR or name (required)")
	count := fs.Int("count", 1, "how many addresses to print")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *subnetRef == "" && fs.NArg() > 0 {
		*subnetRef = fs.Arg(0)
	}
	if *subnetRef == "" {
		return errors.New("free needs --subnet")
	}
	st, err := openStore(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	sub, err := st.ResolveSubnet(context.Background(), *subnetRef)
	if err != nil {
		return err
	}
	hosts, err := st.ListHosts(context.Background())
	if err != nil {
		return err
	}
	p := mustPrefix(sub.CIDR)
	var used []netip.Addr
	for _, h := range hosts {
		addr, err := ipam.ParseAddr(h.IP)
		if err == nil {
			used = append(used, addr)
		}
	}
	var skip []netip.Addr
	if sub.Gateway != "" {
		if gw, err := ipam.ParseAddr(sub.Gateway); err == nil {
			skip = append(skip, gw)
		}
	}
	free, err := ipam.NextFree(p, used, skip, *count)
	if err != nil {
		if errors.Is(err, ipam.ErrExhausted) {
			return fmt.Errorf("no free addresses left in %s", sub.CIDR)
		}
		return err
	}
	for _, addr := range free {
		fmt.Println(addr.String())
	}
	return nil
}

func runExport(args []string) error {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	dbPath := fs.String("db", defaultDB(), "SQLite database file")
	format := fs.String("format", export.FormatCSV, "csv, dnsmasq or unifi")
	subnetRef := fs.String("subnet", "", "only export this subnet")
	out := fs.String("out", "", "write to a file instead of stdout")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, err := openStore(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	ctx := context.Background()
	hosts, err := st.ListHosts(ctx)
	if err != nil {
		return err
	}
	subnets, err := st.ListSubnets(ctx)
	if err != nil {
		return err
	}
	byID := make(map[int64]store.Subnet, len(subnets))
	for _, sub := range subnets {
		byID[sub.ID] = sub
	}
	var filter *store.Subnet
	if *subnetRef != "" {
		sub, err := st.ResolveSubnet(ctx, *subnetRef)
		if err != nil {
			return err
		}
		filter = sub
	}
	entries := make([]export.Host, 0, len(hosts))
	for _, h := range hosts {
		sub, ok := byID[h.SubnetID]
		if !ok {
			continue
		}
		if filter != nil && sub.ID != filter.ID {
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
	body, err := export.Render(*format, entries)
	if err != nil {
		return err
	}
	if *out == "" {
		fmt.Print(body)
		return nil
	}
	if err := os.WriteFile(*out, []byte(body), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", *out, err)
	}
	fmt.Printf("wrote %s\n", *out)
	return nil
}

func runImport(args []string) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	dbPath := fs.String("db", defaultDB(), "SQLite database file")
	path := fs.String("csv", "", "CSV file to import (- for stdin)")
	state := fs.String("state", "", "state to apply to every imported host")
	dryRun := fs.Bool("dry-run", false, "parse and report without writing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *path == "" && fs.NArg() > 0 {
		*path = fs.Arg(0)
	}
	if *path == "" {
		return errors.New("import needs --csv")
	}
	content, err := readInput(*path)
	if err != nil {
		return err
	}
	records, err := importer.ParseCSV(strings.NewReader(content))
	if err != nil {
		return err
	}
	if *state != "" {
		if _, err := store.ParseState(*state); err != nil {
			return err
		}
	}
	st, err := openStore(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()
	var created, updated, skipped int
	for _, rec := range records {
		host := store.Host{
			IP: rec.IP, MAC: rec.MAC, Hostname: rec.Hostname, Owner: rec.Owner,
			Note: rec.Note, Tags: rec.Tags, State: store.State(rec.State),
		}
		if *state != "" {
			host.State = store.State(*state)
		}
		if *dryRun {
			if _, err := st.GetHostByIP(ctx, rec.IP); err == nil {
				updated++
			} else {
				created++
			}
			continue
		}
		res, err := st.UpsertHost(ctx, host)
		if err != nil {
			if errors.Is(err, store.ErrInvalid) && strings.Contains(err.Error(), "no subnet contains") {
				skipped++
				fmt.Fprintf(os.Stderr, "skipped %s: no subnet contains it\n", rec.IP)
				continue
			}
			return fmt.Errorf("%s: %w", rec.IP, err)
		}
		if res.Created {
			created++
		} else {
			updated++
		}
	}
	verb := "imported"
	if *dryRun {
		verb = "would import"
	}
	fmt.Printf("%s %d host(s): %d new, %d updated, %d skipped\n", verb, created+updated, created, updated, skipped)
	return nil
}

func runScan(args []string) error {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	dbPath := fs.String("db", defaultDB(), "SQLite database file")
	neigh := fs.String("neigh", "", "file with \"ip neigh\" output (- for stdin)")
	nmap := fs.String("nmap", "", "file with nmap -oG output (- for stdin)")
	create := fs.Bool("create", false, "add hosts that are not in the ledger yet")
	dryRun := fs.Bool("dry-run", false, "report what would change")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *neigh == "" && *nmap == "" && fs.NArg() > 0 {
		*neigh = fs.Arg(0)
	}
	if *neigh == "" && *nmap == "" {
		return errors.New("scan needs --neigh or --nmap (use - to read stdin)")
	}
	var (
		content string
		format  string
		err     error
	)
	switch {
	case *neigh != "":
		content, err = readInput(*neigh)
		format = importer.SourceNeigh
	case *nmap != "":
		content, err = readInput(*nmap)
		format = importer.SourceNmap
	}
	if err != nil {
		return err
	}
	records, err := importer.Parse(content, format)
	if err != nil {
		return err
	}
	st, err := openStore(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()
	seen := time.Now().UTC().Truncate(time.Second)
	var matched, added, unknown int
	for _, rec := range records {
		host, err := st.GetHostByIP(ctx, rec.IP)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				return err
			}
			if !*create {
				unknown++
				continue
			}
			if *dryRun {
				added++
				continue
			}
			_, err := st.CreateHost(ctx, store.Host{
				IP: rec.IP, MAC: rec.MAC, Hostname: rec.Hostname, State: store.StateDHCP, LastSeen: &seen,
			})
			if err != nil {
				if errors.Is(err, store.ErrInvalid) && strings.Contains(err.Error(), "no subnet contains") {
					unknown++
					continue
				}
				return fmt.Errorf("%s: %w", rec.IP, err)
			}
			added++
			continue
		}
		if *dryRun {
			matched++
			continue
		}
		merged := *host
		if rec.MAC != "" {
			merged.MAC = rec.MAC
		}
		if rec.Hostname != "" && merged.Hostname == "" {
			merged.Hostname = rec.Hostname
		}
		merged.LastSeen = &seen
		if _, err := st.UpdateHost(ctx, merged); err != nil {
			return fmt.Errorf("%s: %w", rec.IP, err)
		}
		matched++
	}
	fmt.Printf("scanned %d address(es): %d matched, %d added, %d outside every subnet\n",
		len(records), matched, added, unknown)
	if unknown > 0 && !*create {
		fmt.Println("hint: --create adds unknown hosts as dhcp leases")
	}
	return nil
}

func runList(args []string) error {
	kind := "hosts"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		kind, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	dbPath := fs.String("db", defaultDB(), "SQLite database file")
	subnetRef := fs.String("subnet", "", "only list hosts in this subnet")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, err := openStore(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()

	switch kind {
	case "subnets", "subnet":
		allocs, err := st.Allocations(ctx, 3)
		if err != nil {
			return err
		}
		if len(allocs) == 0 {
			fmt.Println("no subnets yet: netledger add subnet --cidr 192.168.10.0/24 --name LAN")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "CIDR\tNAME\tVLAN\tGATEWAY\tUSED\tNEXT FREE")
		for _, a := range allocs {
			vlan := "-"
			if a.Subnet.VLAN != nil {
				vlan = strconv.Itoa(*a.Subnet.VLAN)
			}
			gw := a.Subnet.Gateway
			if gw == "" {
				gw = "-"
			}
			next := strings.Join(a.NextFree, " ")
			if next == "" {
				next = "none"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d/%d\t%s\n", a.Subnet.CIDR, orDash(a.Subnet.Name), vlan, gw, a.Used, a.Usable, next)
		}
		return w.Flush()
	case "hosts", "host":
		var hosts []store.Host
		var err error
		if *subnetRef != "" {
			sub, err := st.ResolveSubnet(ctx, *subnetRef)
			if err != nil {
				return err
			}
			hosts, err = st.ListHostsInSubnet(ctx, sub.ID)
		} else {
			hosts, err = st.ListHosts(ctx)
		}
		if err != nil {
			return err
		}
		if len(hosts) == 0 {
			fmt.Println("no hosts yet: netledger add --ip 192.168.10.20 --hostname nas")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "IP\tHOSTNAME\tMAC\tSTATE\tTAGS\tOWNER")
		for _, h := range hosts {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", h.IP, orDash(h.Hostname), orDash(h.MAC), h.State,
				orDash(strings.Join(h.Tags, ",")), orDash(h.Owner))
		}
		return w.Flush()
	}
	return fmt.Errorf("list takes \"subnets\" or \"hosts\", not %q", kind)
}

func runRemove(args []string) error {
	kind := "host"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		kind, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("rm", flag.ContinueOnError)
	dbPath := fs.String("db", defaultDB(), "SQLite database file")
	ip := fs.String("ip", "", "host address")
	cidr := fs.String("cidr", "", "subnet id, CIDR or name")
	force := fs.Bool("force", false, "delete the subnet and its hosts")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, err := openStore(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()

	switch kind {
	case "host":
		if *ip == "" {
			return errors.New("rm host needs --ip")
		}
		host, err := st.GetHostByIP(ctx, *ip)
		if err != nil {
			return err
		}
		if err := st.DeleteHost(ctx, host.ID); err != nil {
			return err
		}
		fmt.Printf("deleted %s\n", host.IP)
		return nil
	case "subnet":
		if *cidr == "" {
			return errors.New("rm subnet needs --cidr")
		}
		sub, err := st.ResolveSubnet(ctx, *cidr)
		if err != nil {
			return err
		}
		if err := st.DeleteSubnet(ctx, sub.ID, *force); err != nil {
			return err
		}
		fmt.Printf("deleted %s\n", sub.CIDR)
		return nil
	}
	return fmt.Errorf("rm takes \"host\" or \"subnet\", not %q", kind)
}

func readInput(path string) (string, error) {
	if path == "-" {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return "", fmt.Errorf("read stdin: %w", err)
		}
		return string(data), nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	return string(data), nil
}

// mustPrefix parses a CIDR the store has already validated.
func mustPrefix(cidr string) netip.Prefix {
	p, err := ipam.ParsePrefix(cidr)
	if err != nil {
		return netip.Prefix{}
	}
	return p
}

func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
