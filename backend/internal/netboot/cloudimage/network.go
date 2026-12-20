package cloudimage

import (
	"fmt"
	"net/netip"

	"github.com/menta2k/universe/backend/internal/biz"
)

// ProdMACPlaceholder stands for the address of the production network card,
// which only the install script can find out.
const ProdMACPlaceholder = "__PROD_MAC__"

// netplan is the part of netplan's format that the seed uses. NoCloud expects
// it without the outer "network:" key.
type netplan struct {
	Version   int            `yaml:"version"`
	Ethernets map[string]nic `yaml:"ethernets"`
}

type nic struct {
	Match       match        `yaml:"match"`
	DHCP4       bool         `yaml:"dhcp4"`
	Optional    bool         `yaml:"optional,omitempty"`
	Addresses   []string     `yaml:"addresses,omitempty"`
	Routes      []route      `yaml:"routes,omitempty"`
	Nameservers *nameservers `yaml:"nameservers,omitempty"`
}

type match struct {
	MAC  string `yaml:"macaddress,omitempty"`
	Name string `yaml:"name,omitempty"`
}

type route struct {
	To  string `yaml:"to"`
	Via string `yaml:"via"`
}

type nameservers struct {
	Addresses []string `yaml:"addresses"`
}

// networkConfig gives the production card its static address and leaves every
// other card alone. Without a production network all cards use DHCP, as on
// Flatcar; none of them may hold up the start.
func networkConfig(m *biz.Machine, defaultDNS []string) (netplan, error) {
	n := m.InstallNetwork
	if n.Address == "" {
		return netplan{Version: 2, Ethernets: map[string]nic{
			"all": {Match: match{Name: "e*"}, DHCP4: true, Optional: true}}}, nil
	}
	addr, err := netip.ParsePrefix(n.Address)
	if err != nil {
		return netplan{}, fmt.Errorf("production address: %w", err)
	}
	card := nic{Match: match{MAC: ProdMACPlaceholder}, Addresses: []string{addr.String()}}
	if n.Gateway != "" {
		gw, err := netip.ParseAddr(n.Gateway)
		if err != nil {
			return netplan{}, fmt.Errorf("gateway: %w", err)
		}
		card.Routes = []route{{To: "default", Via: gw.String()}}
	}
	servers := n.DNS
	if len(servers) == 0 {
		servers = defaultDNS
	}
	if len(servers) > 0 {
		card.Nameservers = &nameservers{}
	}
	for _, s := range servers {
		ip, err := netip.ParseAddr(s)
		if err != nil {
			return netplan{}, fmt.Errorf("dns server: %w", err)
		}
		card.Nameservers.Addresses = append(card.Nameservers.Addresses, ip.String())
	}
	return netplan{Version: 2, Ethernets: map[string]nic{"prod": card}}, nil
}
