# netledger

A tiny IP address ledger for homelabs. One Go binary, one SQLite file, a web UI
compiled into the binary.

![netledger](docs/screenshot.png)

## The problem

You have one or two subnets. You want to know which addresses are taken, what
the MAC of the printer is, and which address is free for the thing you are about
to plug in. NetBox answers all of that, and it also asks you to run Django,
PostgreSQL, Redis and a worker before you can write down four IP addresses. So
the list goes back into a spreadsheet, where nothing validates the address you
typed and nothing knows that `192.168.10.20` is already the NAS.

netledger is the small tool for that gap: one file to run, one file to back up,
and the two things a spreadsheet cannot do. It suggests the next free address in
a subnet, and it exports the list in a form another machine can use.

## What it does

- **Subnets** with CIDR, name, VLAN, gateway, an optional DHCP pool and a description.
- **Hosts** with IP, MAC, hostname, owner, note, tags, state (`static`, `reserved`,
  `dhcp`) and last seen. A host is filed under the most specific subnet that
  contains its address, so a `/24` inside a `/16` works the way you expect.
- **Next free** address in any subnet, in the UI, on the command line, and in the
  JSON API. The gateway is skipped, taken addresses are skipped.
- **Address map**: every usable address in a subnet as a grid, coloured by state,
  so the gaps are visible at a glance. Click a free cell to add a host there.
- **Search** across IP, MAC, hostname, owner, note and tags. `aa:bb:cc` and
  `aabbcc` both match a stored MAC.
- **Exports** that another machine can eat: dnsmasq `dhcp-host` lines, a UniFi
  style reservation CSV, and a plain CSV with every column.
- **Import** from a CSV you already keep, and **scan** a `ip neigh` dump or an
  `nmap -oG` scan to fill in MACs and last-seen times.
- **A CLI** for the headless case, so the ledger works from a script or a cron job.

## Install

From source (Go 1.26 or newer):

```sh
go install github.com/anasref3att/netledger/cmd/netledger@latest
```

Docker, building the image yourself (no prebuilt image is published yet):

```sh
docker build -t netledger . && docker run --rm -p 8080:8080 -v netledger-data:/data netledger
```

Or build a binary directly:

```sh
git clone https://github.com/anasref3att/netledger
cd netledger
make build          # ./netledger, version stamped from git
./netledger serve
```

The binary is self contained: `CGO_ENABLED=0` static build, about 11 MB, no
runtime dependencies. The UI is embedded with `go:embed`.

## Quick start

```sh
$ netledger add subnet --cidr 192.168.10.0/24 --name LAN --vlan 10 \
    --gateway 192.168.10.1 --dhcp-start 192.168.10.100 --dhcp-end 192.168.10.199
added 192.168.10.0/24 (254 usable addresses)

$ netledger add --ip 192.168.10.20 --mac aa:bb:cc:00:00:20 --hostname nas --state reserved --tags storage,backup
added 192.168.10.20 (nas) as reserved

$ netledger add --ip 192.168.10.30 --mac aa:bb:cc:00:00:30 --hostname workstation
added 192.168.10.30 (workstation) as static

$ netledger free --subnet LAN --count 3
192.168.10.2
192.168.10.3
192.168.10.4

$ netledger serve
```

`serve` listens on `:8080` and opens the database `./netledger.db`. Point it
elsewhere with `--addr` and `--db`, or set `NETLEDGER_DB`. Every command takes
`--db`, so a script and the UI can share one file.

## The web UI

![adding a host](docs/add-host.png)

The left column lists the subnets with how much of each one is in use. The
address map draws every usable address in the selected subnet: blue is static,
amber is reserved, teal is a DHCP lease, white with a purple ring is the
gateway. Clicking a free cell opens the add form with the address filled in;
clicking a taken cell edits that host. `?subnet=192.168.10.0/24` in the URL opens
a specific subnet, which is handy for bookmarks.

The map is drawn for IPv4 subnets up to 1024 usable addresses; bigger subnets and
IPv6 subnets fall back to the host table, with a note saying so.

## CLI

| Command | What it does |
| --- | --- |
| `netledger serve` | Start the web UI and API |
| `netledger add [host]` | Add a host (`--ip`, `--mac`, `--hostname`, `--owner`, `--note`, `--tags`, `--state`, `--subnet`) |
| `netledger add subnet` | Add a subnet (`--cidr`, `--name`, `--vlan`, `--gateway`, `--dhcp-start`, `--dhcp-end`, `--description`) |
| `netledger free` | Print the next free address (`--subnet`, `--count`) |
| `netledger export` | Print dnsmasq, UniFi or CSV (`--format`, `--subnet`, `--out`) |
| `netledger import` | Import hosts from a CSV (`--csv`, `--state`, `--dry-run`) |
| `netledger scan` | Fill MACs and last seen from `--neigh` or `--nmap` output, `--create` to add unknown hosts |
| `netledger list subnets` | Table of subnets with usage and next free addresses |
| `netledger list hosts` | Table of hosts (`--subnet` to narrow it) |
| `netledger rm host` / `netledger rm subnet` | Delete (`--ip`, `--cidr`, `--force`) |

```sh
$ netledger list subnets
CIDR             NAME  VLAN  GATEWAY       USED   NEXT FREE
192.168.10.0/24  LAN   10    192.168.10.1  4/254  192.168.10.2 192.168.10.3 192.168.10.4
192.168.20.0/24  IoT   20    192.168.20.1  0/254  192.168.20.2 192.168.20.3 192.168.20.4

$ netledger list hosts --subnet LAN
IP             HOSTNAME     MAC                STATE     TAGS            OWNER
192.168.10.20  nas          aa:bb:cc:00:00:20  reserved  storage,backup  -
192.168.10.21  printer      aa:bb:cc:00:00:21  reserved  -               -
192.168.10.30  workstation  aa:bb:cc:00:00:30  static    -               -
192.168.10.31  laptop       aa:bb:cc:00:00:31  dhcp      -               -
```

## Exports

### dnsmasq

Only hosts that have a MAC and a fixed allocation (`static` or `reserved`) are
exported: a dynamic lease belongs to the DHCP server, not to a reservation file.

```sh
$ netledger export --format dnsmasq
# netledger: 3 dnsmasq dhcp-host reservation(s)
# paste into /etc/dnsmasq.d/netledger.conf
dhcp-host=aa:bb:cc:00:00:20,192.168.10.20,nas
dhcp-host=aa:bb:cc:00:00:21,192.168.10.21,printer
dhcp-host=aa:bb:cc:00:00:30,192.168.10.30,workstation
```

### UniFi reservation CSV

A plain CSV shaped like the client import in UniFi controllers: `mac`, `ip`,
`name`, `network`. Check it against your controller version before importing.

```sh
$ netledger export --format unifi
mac,ip,name,network
aa:bb:cc:00:00:20,192.168.10.20,nas,LAN
aa:bb:cc:00:00:21,192.168.10.21,printer,LAN
aa:bb:cc:00:00:30,192.168.10.30,workstation,LAN
```

### Plain CSV

Every host, every column, tags separated by `;`.

```sh
$ netledger export --format csv
ip,mac,hostname,state,subnet,vlan,owner,tags,last_seen,note
192.168.10.20,aa:bb:cc:00:00:20,nas,reserved,192.168.10.0/24,10,,storage;backup,,
192.168.10.21,aa:bb:cc:00:00:21,printer,reserved,192.168.10.0/24,10,,,,
192.168.10.30,aa:bb:cc:00:00:30,workstation,static,192.168.10.0/24,10,,,,
192.168.10.31,aa:bb:cc:00:00:31,laptop,dhcp,192.168.10.0/24,10,,,,
```

`--subnet LAN` narrows any export to one subnet, and `--out file` writes to a
file instead of stdout. The web UI downloads the same three formats.

## Importing what you already have

A CSV only needs an IP column. Column names are matched loosely, so `IP`,
`IP Address`, `address` and `ip_address` all work, as do `mac`/`MAC Address`,
`hostname`/`name`/`host`, `owner`, `note`/`description`, `tags` and `state`.
Tags may be separated by `;`, `|` or `,`.

```sh
$ netledger import --csv hosts.csv
imported 1 host(s): 1 new, 0 updated, 0 skipped
```

To fill in MACs from what the network already knows:

```sh
$ ip neigh > neigh.txt
$ nmap -sn -oG scan.txt 192.168.10.0/24
$ netledger scan --neigh neigh.txt
scanned 3 address(es): 2 matched, 0 added, 1 outside every subnet
hint: --create adds unknown hosts as dhcp leases

$ netledger scan --neigh neigh.txt --create
scanned 3 address(es): 2 matched, 1 added, 0 outside every subnet
```

`scan` reads `ip neigh` and `nmap -oG` output, merges MACs into hosts it already
knows, and refreshes their last-seen time. Neighbours in `FAILED` or `INCOMPLETE`
state are ignored: those are not devices anyone can see. Addresses outside every
subnet are counted and left alone unless `--create` is used.

## How it stores things

Two tables in one SQLite file:

- `subnets`: `cidr` (unique), `name`, `vlan`, `gateway`, `dhcp_start`, `dhcp_end`, `description`
- `hosts`: `ip` (unique), `mac`, `hostname`, `owner`, `note`, `tags`, `state`, `subnet_id`, `last_seen`

WAL mode, foreign keys on, `user_version` for schema migrations. Backing up is
copying the file (plus `-wal` if the server is running). Addresses are stored in
their canonical text form, so `192.168.010.020` cannot sneak in as a second row.

## HTTP API

The UI is a plain client of this API, so anything the UI does can be scripted.

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/api/state` | Subnets with usage, hosts, counts |
| GET | `/api/search?q=` | Search hosts |
| GET | `/api/free?subnet=&count=` | Next free addresses |
| GET | `/api/export?format=csv\|dnsmasq\|unifi&subnet=` | Render an export |
| POST | `/api/subnets`, `PUT/DELETE /api/subnets/<built-in function id>` | Subnet CRUD |
| POST | `/api/hosts`, `PUT/DELETE /api/hosts/<built-in function id>` | Host CRUD |
| GET | `/api/health` | Version and liveness |

Errors come back as `{"error": "..."}` with 400 for bad input, 404 for a
missing row, and 409 for a duplicate or a subnet that still has hosts.

## Tests

```sh
$ go test ./...
?   	github.com/anasref3att/netledger/cmd/netledger	[no test files]
ok  	github.com/anasref3att/netledger/internal/export	0.001s
ok  	github.com/anasref3att/netledger/internal/importer	0.001s
ok  	github.com/anasref3att/netledger/internal/ipam	0.001s
ok  	github.com/anasref3att/netledger/internal/store	0.011s
ok  	github.com/anasref3att/netledger/internal/web	0.008s
```

Covered: address maths (`/31`, `/32`, `/30`, `/25`, `/23`, IPv6 blocks, prefix
masking), next-free allocation including gateway skipping and exhaustion, subnet
and host validation, nested subnets, upsert merging, every exporter against a
golden output, the CSV/`ip neigh`/`nmap` parsers, and the HTTP handlers with
`httptest`. `go vet` and `gofmt` are clean, and CI runs all three on every push.

## Project layout

```
cmd/netledger/        CLI: serve, add, free, export, import, scan, list, rm
internal/ipam/        address maths: usable blocks, next free, MAC normalising
internal/store/       SQLite schema, validation, queries
internal/export/      dnsmasq, UniFi and CSV renderers
internal/importer/    CSV, ip neigh and nmap grepable parsers
internal/web/         HTTP API plus the embedded single page UI
```

## What v1 is not

- No authentication. The server has no login, so run it on localhost or behind
  something that does authentication.
- No multi-user editing, no audit log, no undo.
- No DHCP or DNS integration: it reads and writes files, it does not talk to
  dnsmasq or your controller.
- No IPv6 address map. IPv6 subnets are supported in the data model and the
  tables, but the grid is IPv4 only.
- No prebuilt container image and no release binaries yet; the roadmap has both.
- The UniFi CSV is a plain `mac,ip,name,network` file. It is not tested against
  every controller version.
- No bulk edit, no subnets nested deeper than the address match, no custom fields.

## Roadmap

- Publish a multi-arch container image and signed release binaries.
- Import `dnsmasq.leases` and a dnsmasq config back into the ledger.
- A per-subnet history of what changed, so a re-scan does not silently overwrite.
- Filters saved in the URL (`?tag=iot`) and a print view for the address map.
- IPv6 grid for the prefixes that fit on a screen.

## License

MIT. See [LICENSE](LICENSE).
