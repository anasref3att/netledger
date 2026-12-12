// Package ipam holds the address arithmetic netledger needs: the usable range
// of a CIDR, the next free address inside it, and small helpers for sorting
// addresses and normalising MACs.
package ipam

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"net"
	"net/netip"
	"sort"
	"strings"
)

// ErrEmptyBlock is returned for a prefix with no usable addresses.
var ErrEmptyBlock = errors.New("prefix has no usable addresses")

// ErrExhausted is returned when every usable address in a prefix is taken.
var ErrExhausted = errors.New("no free addresses left")

// Block is the usable address space of a prefix. For IPv4 the network and
// broadcast addresses are excluded, except for /31 and /32 prefixes where both
// addresses are usable (RFC 3021).
type Block struct {
	Prefix netip.Prefix
	First  netip.Addr
	Last   netip.Addr
	Size   uint64 // usable addresses, saturated at math.MaxUint64
}

// BlockFor returns the usable address block of p.
func BlockFor(p netip.Prefix) (Block, error) {
	if !p.IsValid() {
		return Block{}, fmt.Errorf("invalid prefix %q", p)
	}
	p = p.Masked()
	addr := p.Addr()
	bits := p.Bits()
	var first, last netip.Addr
	switch {
	case addr.Is4() && bits == 32, addr.Is6() && bits == 128:
		first, last = addr, addr
	case addr.Is4() && bits == 31:
		first, last = addr, next(addr)
	case addr.Is4():
		first, last = next(addr), prev(lastAddr(p))
	default:
		first, last = next(addr), lastAddr(p)
	}
	if !first.IsValid() || !last.IsValid() || last.Less(first) {
		return Block{}, ErrEmptyBlock
	}
	return Block{Prefix: p, First: first, Last: last, Size: count(first, last)}, nil
}

// NextFree returns up to n free addresses in p, lowest first. Addresses in used
// and skip count as taken, which lets a caller hold back a gateway.
func NextFree(p netip.Prefix, used, skip []netip.Addr, n int) ([]netip.Addr, error) {
	block, err := BlockFor(p)
	if err != nil {
		return nil, err
	}
	if n <= 0 {
		return nil, nil
	}
	taken := make(map[netip.Addr]struct{}, len(used)+len(skip))
	for _, a := range used {
		if a.IsValid() {
			taken[a.Unmap()] = struct{}{}
		}
	}
	for _, a := range skip {
		if a.IsValid() {
			taken[a.Unmap()] = struct{}{}
		}
	}
	out := make([]netip.Addr, 0, n)
	for candidate := block.First; candidate.IsValid() && !block.Last.Less(candidate) && len(out) < n; candidate = next(candidate) {
		if _, ok := taken[candidate]; ok {
			continue
		}
		out = append(out, candidate)
	}
	if len(out) == 0 {
		return nil, ErrExhausted
	}
	return out, nil
}

// Contains reports whether addr falls inside p.
func Contains(p netip.Prefix, addr netip.Addr) bool {
	if !p.IsValid() || !addr.IsValid() {
		return false
	}
	return p.Masked().Contains(addr.Unmap().WithZone(""))
}

// ParseAddr parses an IP address and rejects zones.
func ParseAddr(s string) (netip.Addr, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil {
		return netip.Addr{}, fmt.Errorf("invalid IP address %q", s)
	}
	return addr.Unmap().WithZone(""), nil
}

// ParsePrefix parses a CIDR and returns it masked.
func ParsePrefix(s string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(strings.TrimSpace(s))
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("invalid CIDR %q", s)
	}
	return p.Masked(), nil
}

// Overlaps reports whether two prefixes share any address.
func Overlaps(a, b netip.Prefix) bool {
	if !a.IsValid() || !b.IsValid() {
		return false
	}
	return a.Contains(b.Masked().Addr()) || b.Contains(a.Masked().Addr())
}

// SortAddrs sorts addresses in ascending order in place.
func SortAddrs(addrs []netip.Addr) {
	sort.Slice(addrs, func(i, j int) bool { return addrs[i].Less(addrs[j]) })
}

// NormalizeMAC returns a MAC in lowercase colon form, or an error when s is not
// a six byte hardware address. An empty string is not an error.
func NormalizeMAC(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	hw, err := net.ParseMAC(s)
	if err != nil {
		return "", fmt.Errorf("invalid MAC address %q", s)
	}
	if len(hw) != 6 {
		return "", fmt.Errorf("MAC address %q is not a 48 bit address", s)
	}
	return strings.ToLower(hw.String()), nil
}

func prev(addr netip.Addr) netip.Addr {
	p := addr.Prev()
	if !p.IsValid() {
		return netip.Addr{}
	}
	return p
}

func next(addr netip.Addr) netip.Addr {
	n := addr.Next()
	if !n.IsValid() {
		return netip.Addr{}
	}
	return n
}

func lastAddr(p netip.Prefix) netip.Addr {
	addr := p.Masked().Addr()
	bits := p.Bits()
	if addr.Is4() {
		b := addr.As4()
		for i := 0; i < 32; i++ {
			if i >= bits {
				b[i/8] |= 1 << uint(7-i%8)
			}
		}
		return netip.AddrFrom4(b)
	}
	b := addr.As16()
	for i := 0; i < 128; i++ {
		if i >= bits {
			b[i/8] |= 1 << uint(7-i%8)
		}
	}
	return netip.AddrFrom16(b)
}

func count(first, last netip.Addr) uint64 {
	if first.Is4() != last.Is4() {
		return 0
	}
	var fb, lb []byte
	if first.Is4() {
		f, l := first.As4(), last.As4()
		fb, lb = f[:], l[:]
	} else {
		f, l := first.As16(), last.As16()
		fb, lb = f[:], l[:]
	}
	n := new(big.Int).SetBytes(lb)
	n.Sub(n, new(big.Int).SetBytes(fb))
	n.Add(n, big.NewInt(1))
	if !n.IsUint64() {
		return math.MaxUint64
	}
	return n.Uint64()
}
