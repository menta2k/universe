package ignition

import (
	"fmt"
	"net"
	"net/netip"
	"strings"

	"github.com/menta2k/universe/backend/internal/biz"
)

const (
	prodNetworkPath = "/etc/systemd/network/00-netbootd-prod.network"
	provNetworkPath = "/etc/systemd/network/00-netbootd-prov.network"
	// prodMACPlaceholder is replaced by install.sh once the production NIC is
	// detected (research R5).
	prodMACPlaceholder = "__PROD_MAC__"
)

// networkFiles renders the installed system's systemd-networkd units for the
// machine's production network (research R5): the production NIC, matched by
// the MAC install.sh detects, gets the static address; the provisioning (boot)
// NIC is left unmanaged so it holds no address or route. Without a production
// network no units are written and Flatcar's default (DHCP) applies.
//
// On a single-NIC machine install.sh puts the boot MAC in the prod unit too;
// networkd applies the first matching .network file in lexical order, and
// "-prod" sorts before "-prov", so the static config wins.
func networkFiles(m *biz.Machine, defaultDNS []string) ([]file, error) {
	n := m.InstallNetwork
	if n.Address == "" {
		return nil, nil
	}
	mac, err := net.ParseMAC(m.MAC)
	if err != nil {
		return nil, fmt.Errorf("machine mac: %w", err)
	}
	prefix, err := netip.ParsePrefix(n.Address)
	if err != nil {
		return nil, fmt.Errorf("install network address: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[Match]\nMACAddress=%s\n\n[Network]\nAddress=%s\n", prodMACPlaceholder, prefix)
	if n.Gateway != "" {
		gw, err := netip.ParseAddr(n.Gateway)
		if err != nil {
			return nil, fmt.Errorf("install network gateway: %w", err)
		}
		fmt.Fprintf(&b, "Gateway=%s\n", gw)
	}
	dns := n.DNS
	if len(dns) == 0 {
		dns = defaultDNS
	}
	for _, d := range dns {
		a, err := netip.ParseAddr(d)
		if err != nil {
			return nil, fmt.Errorf("install network dns %q: %w", d, err)
		}
		fmt.Fprintf(&b, "DNS=%s\n", a)
	}
	prov := fmt.Sprintf("[Match]\nMACAddress=%s\n\n[Link]\nUnmanaged=yes\n", strings.ToLower(mac.String()))
	return []file{
		newFile(prodNetworkPath, 0o644, b.String()),
		newFile(provNetworkPath, 0o644, prov),
	}, nil
}
