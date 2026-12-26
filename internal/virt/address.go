package virt

import (
	"net"
	"strconv"

	"libvirt.org/go/libvirtxml"

	"github.com/hk9890/werft/internal/domxml"
	"github.com/hk9890/werft/internal/failure"
)

// DomainAddresses are the ways to reach the running domain: vsock/<cid> when
// it has a vsock CID, and the IPv4 DHCP leases of its MACs on libvirt
// networks. Both are empty when the domain does not run or has none.
func DomainAddresses(h Hypervisor, name string) (cid string, ips []string) {
	cid, leases, _ := domainAddresses(h, name)
	for _, l := range leases {
		ips = append(ips, l.IP)
	}
	return cid, ips
}

// VsockAddress is vsock/<cid> of the running domain, which must have a vsock
// device.
func VsockAddress(h Hypervisor, name string) (string, error) {
	d, err := runningDomain(h, name)
	if err != nil {
		return "", err
	}
	cid := vsockAddress(d)
	if cid == "" {
		return "", failure.New(failure.Failed, "the running %s has no vsock CID", name)
	}
	return cid, nil
}

// DomainLeases are the IPv4 DHCP leases of the domain's MACs; a network
// that does not exist has none. libvirt keeps a lease until it expires, also
// after the domain stopped, so a lease alone does not show that the guest is
// up: compare two reads with NewLeases.
func DomainLeases(h Hypervisor, name string) ([]DHCPLease, error) {
	_, leases, err := domainAddresses(h, name)
	return leases, err
}

// NewLeases are the leases in now the guest took after before was read:
// one with an address not in before, or one that expires later than it did
// there. A lease that never expires has expiry 0 and shows no renewal; it
// counts as new.
func NewLeases(before, now []DHCPLease) []DHCPLease {
	expiry := map[string]int64{}
	for _, l := range before {
		expiry[l.IP] = l.Expiry
	}
	var out []DHCPLease
	for _, l := range now {
		if old, ok := expiry[l.IP]; !ok || l.Expiry > old || l.Expiry == 0 {
			out = append(out, l)
		}
	}
	return out
}

// NewestLease is the IP of the lease that expires last: a running guest
// renews its current lease, and an old one does not renew. It is empty when
// the leases do not show one newest lease: none, a tie, or a lease that never
// expires beside another.
func NewestLease(leases []DHCPLease) string {
	if len(leases) == 1 {
		return leases[0].IP
	}
	var newest DHCPLease
	tie := false
	for _, l := range leases {
		if l.Expiry == 0 {
			return ""
		}
		if l.Expiry == newest.Expiry {
			tie = true
		}
		if l.Expiry > newest.Expiry {
			newest, tie = l, false
		}
	}
	if tie {
		return ""
	}
	return newest.IP
}

// LeasesOfMAC are the leases of one NIC.
func LeasesOfMAC(leases []DHCPLease, mac string) []DHCPLease {
	var out []DHCPLease
	for _, l := range leases {
		if l.MAC == mac {
			out = append(out, l)
		}
	}
	return out
}

// CurrentIP is the newest lease of the first NIC, else its first lease, else
// empty.
func CurrentIP(leases []DHCPLease) string {
	if len(leases) == 0 {
		return ""
	}
	if ip := NewestLease(LeasesOfMAC(leases, leases[0].MAC)); ip != "" {
		return ip
	}
	return leases[0].IP
}

func domainAddresses(h Hypervisor, name string) (cid string, leases []DHCPLease, err error) {
	d, err := runningDomain(h, name)
	if err != nil {
		return "", nil, err
	}
	for _, i := range domxml.Interfaces(d) {
		if i.Network == "" || i.MAC == "" {
			continue
		}
		ls, lerr := h.DHCPLeases(i.Network, i.MAC)
		if lerr != nil && !failure.Is(lerr, failure.NotFound) && err == nil {
			err = lerr
		}
		for _, l := range ls {
			if net.ParseIP(l.IP).To4() != nil {
				leases = append(leases, l)
			}
		}
	}
	return vsockAddress(d), leases, err
}

func runningDomain(h Hypervisor, name string) (*libvirtxml.Domain, error) {
	text, err := h.DomainXML(name, false)
	if err != nil {
		return nil, err
	}
	return domxml.Parse(text)
}

// vsockAddress is vsock/<cid> of d, empty when it has no vsock CID.
func vsockAddress(d *libvirtxml.Domain) string {
	c, ok := domxml.VsockCID(d)
	if !ok {
		return ""
	}
	return "vsock/" + strconv.FormatUint(uint64(c), 10)
}
