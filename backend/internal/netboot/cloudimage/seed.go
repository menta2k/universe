// Package cloudimage renders what a virtual machine needs to install and
// configure itself from the Ubuntu minimal cloud image (004).
package cloudimage

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"reflect"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/menta2k/universe/backend/internal/biz"
)

const defaultUsername = "ubuntu"

var (
	hostnameRe     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	usernameRe     = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	sessionIDRe    = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	passwordHashRe = regexp.MustCompile(`^\$[0-9a-z]+\$[A-Za-z0-9./$=,-]+$`)
)

// Input is everything needed to render a machine's documents.
type Input struct {
	SessionID string
	Machine   *biz.Machine
	Profile   *biz.Profile
}

// Seed holds cloud-init's NoCloud files. NetworkConfig may contain
// ProdMACPlaceholder, which the install script replaces.
type Seed struct {
	UserData      string
	MetaData      string
	NetworkConfig string
}

type userData struct {
	// ManageEtcHosts "localhost" adds the host's own name to /etc/hosts.
	ManageEtcHosts string `yaml:"manage_etc_hosts"`
	DisableRoot    bool     `yaml:"disable_root"`
	SSHPasswords   bool     `yaml:"ssh_pwauth"`
	Timezone       string   `yaml:"timezone,omitempty"`
	Users          []user   `yaml:"users"`
	Packages       []string `yaml:"packages,omitempty"`
}

type user struct {
	Name         string   `yaml:"name"`
	Groups       []string `yaml:"groups"`
	Shell        string   `yaml:"shell"`
	Sudo         string   `yaml:"sudo"`
	LockPassword bool     `yaml:"lock_passwd"`
	PasswordHash string   `yaml:"hashed_passwd,omitempty"`
	Keys         []string `yaml:"ssh_authorized_keys"`
}

type metaData struct {
	InstanceID string `yaml:"instance-id"`
	Hostname   string `yaml:"local-hostname"`
}

// RenderSeed renders and checks the first-boot settings. It returns either
// all documents or an error, never a part of them.
func RenderSeed(in Input) (Seed, error) {
	if err := in.validate(); err != nil {
		return Seed{}, err
	}
	network, err := networkConfig(in.Machine, in.Profile.DefaultDNS)
	if err != nil {
		return Seed{}, err
	}
	p := in.Profile
	account := user{
		Name: p.InstallUsername, Groups: []string{"adm", "sudo"}, Shell: "/bin/bash",
		Sudo: "ALL=(ALL) NOPASSWD:ALL", LockPassword: p.InstallPasswordHash == "",
		PasswordHash: p.InstallPasswordHash, Keys: trimmed(p.SSHAuthorizedKeys),
	}
	if account.Name == "" {
		account.Name = defaultUsername
	}
	var s Seed
	if s.UserData, err = encode(userData{
		ManageEtcHosts: "localhost", DisableRoot: true, Timezone: p.Timezone, Users: []user{account},
		Packages: trimmedNonEmpty(p.Packages),
	}); err != nil {
		return Seed{}, fmt.Errorf("user-data: %w", err)
	}
	s.UserData = "#cloud-config\n" + s.UserData
	if s.MetaData, err = encode(metaData{InstanceID: in.SessionID, Hostname: in.Machine.Name}); err != nil {
		return Seed{}, fmt.Errorf("meta-data: %w", err)
	}
	if s.NetworkConfig, err = encode(network); err != nil {
		return Seed{}, fmt.Errorf("network-config: %w", err)
	}
	return s, nil
}

func (in Input) validate() error {
	if in.Machine == nil || in.Profile == nil {
		return errors.New("machine and profile are required")
	}
	p := in.Profile
	if p.OSFamily != biz.OSUbuntuCloud {
		return fmt.Errorf("profile os_family is %q, not %s", p.OSFamily, biz.OSUbuntuCloud)
	}
	if !sessionIDRe.MatchString(in.SessionID) {
		return fmt.Errorf("invalid session id %q", in.SessionID)
	}
	if !hostnameRe.MatchString(in.Machine.Name) {
		return fmt.Errorf("machine name %q is not a valid hostname", in.Machine.Name)
	}
	if hw, err := net.ParseMAC(in.Machine.MAC); err != nil || len(hw) != 6 {
		return fmt.Errorf("invalid machine MAC %q", in.Machine.MAC)
	}
	if p.InstallUsername != "" && !usernameRe.MatchString(p.InstallUsername) || p.InstallUsername == "root" {
		return fmt.Errorf("invalid install username %q", p.InstallUsername)
	}
	if p.InstallPasswordHash != "" && !passwordHashRe.MatchString(p.InstallPasswordHash) {
		return errors.New("invalid password hash") // never the value itself
	}
	if p.Timezone != "" && !biz.ValidTimezone(p.Timezone) {
		return fmt.Errorf("invalid time zone %q", p.Timezone)
	}
	return validateKeys(p.SSHAuthorizedKeys)
}

func validateKeys(keys []string) error {
	if len(keys) == 0 {
		return errors.New("at least one SSH key is required")
	}
	for i, k := range trimmed(keys) {
		if k == "" || strings.ContainsFunc(k, func(r rune) bool { return r < ' ' || r == 0x7f }) {
			return fmt.Errorf("ssh key %d is empty or has control characters", i+1)
		}
	}
	return nil
}

// trimmedNonEmpty trims each entry and drops the empties; nil stays nil so the
// omitempty field disappears when there are no packages.
func trimmedNonEmpty(in []string) []string {
	var out []string
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func trimmed(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.TrimSpace(s)
	}
	return out
}

// encode writes v as YAML and reads it back, so that a value the encoder got
// wrong can't reach a machine.
func encode[T any](v T) (string, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	var back T
	if err := yaml.Unmarshal(b.Bytes(), &back); err != nil {
		return "", err
	}
	if !reflect.DeepEqual(v, back) {
		return "", errors.New("the encoded document does not match its input")
	}
	return b.String(), nil
}
