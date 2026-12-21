package biz

import (
	"reflect"
	"strings"
	"testing"
)

const testKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIUnitTestKey000000000000000000000000000 a@b"

func TestValidateMachineKeys(t *testing.T) {
	ok := []string{
		testKey,
		"ssh-rsa AAAAB3NzaC1yc2E",
		"ecdsa-sha2-nistp256 AAAAE2VjZHNh",
		"sk-ssh-ed25519@openssh.com AAAAGnNr",
		"  " + testKey + "\t",
	}
	fields := map[string]string{}
	got := validateMachineKeys(fields, ok)
	if len(fields) != 0 {
		t.Fatalf("valid keys rejected: %v", fields)
	}
	if got[4] != testKey {
		t.Errorf("not trimmed: %q", got[4])
	}
	for bad, want := range map[string]string{
		"":                                      "is empty",
		"hello world":                           "not an SSH public key",
		"ssh-ed25519":                           "not an SSH public key",
		"-----BEGIN OPENSSH PRIVATE KEY----- x": "private key",
		testKey + "\n" + testKey:                "spans lines",
		`from="10.0.0.1" ` + testKey:            "not an SSH public key",
	} {
		fields := map[string]string{}
		validateMachineKeys(fields, []string{bad})
		if !strings.Contains(fields["ssh_authorized_keys"], want) {
			t.Errorf("%q: got %q, want %q", bad, fields["ssh_authorized_keys"], want)
		}
	}
	fields = map[string]string{}
	validateMachineKeys(fields, make([]string, maxMachineKeys+1))
	if !strings.Contains(fields["ssh_authorized_keys"], "at most") {
		t.Errorf("too many keys: %v", fields)
	}
}

func TestWithMachineKeys(t *testing.T) {
	p := &Profile{SSHAuthorizedKeys: []string{"ssh-rsa A", "ssh-rsa B"}}
	if got := withMachineKeys(p, &Machine{}); got != p {
		t.Error("no machine keys: the profile should be returned as is")
	}
	got := withMachineKeys(p, &Machine{SSHAuthorizedKeys: []string{" ssh-rsa B ", "ssh-rsa C"}})
	if want := []string{"ssh-rsa A", "ssh-rsa B", "ssh-rsa C"}; !reflect.DeepEqual(got.SSHAuthorizedKeys, want) {
		t.Errorf("merged = %q, want %q", got.SSHAuthorizedKeys, want)
	}
	if !reflect.DeepEqual(p.SSHAuthorizedKeys, []string{"ssh-rsa A", "ssh-rsa B"}) {
		t.Errorf("profile modified: %q", p.SSHAuthorizedKeys)
	}
}
