// Package bootsrv serves the machine-facing boot HTTP endpoints: iPXE script,
// kernel/initrd streaming, NoCloud seed, and the install-report callback.
package bootsrv

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/valkey-io/valkey-go"

	"github.com/menta2k/universe/backend/internal/biz"
)

// SeedPayload is the one-time credential bundle bound to a boot token.
// It holds only a password HASH, never cleartext (FR-018).
type SeedPayload struct {
	SessionID    string `json:"session_id"`
	MachineID    string `json:"machine_id"`
	PasswordHash string `json:"password_hash"`
	// Flatcar fields (002-flatcar). All omitempty, so 001 Ubuntu payloads
	// encode and resolve exactly as before.
	OSFamily       string `json:"os_family,omitempty"`
	FlatcarVersion string `json:"flatcar_version,omitempty"`
	// Purpose is "install" (empty) or "verify" (first-boot verification).
	Purpose string `json:"purpose,omitempty"`
	// VerifyToken is the verify token issued for this install, reused on
	// Ignition retries (research R12).
	VerifyToken string `json:"verify_token,omitempty"`
	// ScriptToken is the long-lived PurposeScript token minted for this host at
	// provision, staged into the installed system's runner; reused on Ignition
	// retries so one host keeps one token (005).
	ScriptToken string `json:"script_token,omitempty"`
	// DataWipe carries the session's one-shot data-disk wipe (003) so the
	// renderer needs no database read.
	DataWipe bool `json:"data_wipe,omitempty"`
	// Ubuntu cloud image (004). The versions are chosen when the boot script
	// is served and pinned in the token, so the install config and file
	// routes resolve the same files even if a newer image arrives meanwhile.
	ImageVersion string `json:"image_version,omitempty"`
	SupportID    string `json:"support_id,omitempty"`
	LiveVersion  string `json:"live_version,omitempty"`
}

// Token purposes.
const (
	PurposeInstall = "install"
	PurposeVerify  = "verify"
	// PurposeScript authorizes an installed host's script runner to pull,
	// fetch and report its assigned scripts (005). Unlike an install token it
	// is long-lived (the host keeps checking in) and identifies the machine.
	PurposeScript = "script"
)

// IsInstall reports whether the token authorizes the install path (seed,
// Ignition, report); legacy payloads have no purpose and are install tokens.
func (p *SeedPayload) IsInstall() bool { return p.Purpose == "" || p.Purpose == PurposeInstall }

// IsScript reports whether the token authorizes the script-runner channel.
func (p *SeedPayload) IsScript() bool { return p.Purpose == PurposeScript }

// Tokens is the token store the boot server uses (Valkey in production).
type Tokens interface {
	Issue(ctx context.Context, p SeedPayload) (string, error)
	IssueTTL(ctx context.Context, p SeedPayload, ttl time.Duration) (string, error)
	Resolve(ctx context.Context, token string) (*SeedPayload, error)
	Extend(ctx context.Context, token string, ttl time.Duration) error
	Update(ctx context.Context, token string, p SeedPayload) error
	Invalidate(ctx context.Context, token string) error
}

// TokenStore issues and resolves single-use seed tokens (Valkey, TTL'd).
type TokenStore struct {
	vk  valkey.Client
	ttl time.Duration
}

func NewTokenStore(vk valkey.Client, ttl time.Duration) *TokenStore {
	return &TokenStore{vk: vk, ttl: ttl}
}

func seedKey(token string) string { return "seedtoken:" + token }

// Issue creates a token bound to the payload with the configured TTL.
func (s *TokenStore) Issue(ctx context.Context, p SeedPayload) (string, error) {
	return s.IssueTTL(ctx, p, s.ttl)
}

// IssueTTL creates a token bound to the payload with an explicit TTL.
func (s *TokenStore) IssueTTL(ctx context.Context, p SeedPayload, ttl time.Duration) (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate seed token: %w", err)
	}
	token := hex.EncodeToString(buf)
	raw, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("marshal seed payload: %w", err)
	}
	cmd := s.vk.B().Set().Key(seedKey(token)).Value(string(raw)).Ex(ttl).Build()
	if err := s.vk.Do(ctx, cmd).Error(); err != nil {
		return "", fmt.Errorf("store seed token: %w", err)
	}
	return token, nil
}

// Resolve returns the payload for a token, or an error if missing/expired.
// The token is NOT consumed here: subiquity fetches user-data, meta-data and
// vendor-data separately within one boot, so the token must survive the whole
// seed phase. It expires by TTL and is invalidated on terminal report.
func (s *TokenStore) Resolve(ctx context.Context, token string) (*SeedPayload, error) {
	cmd := s.vk.B().Get().Key(seedKey(token)).Build()
	raw, err := s.vk.Do(ctx, cmd).ToString()
	if err != nil {
		return nil, fmt.Errorf("seed token not found or expired")
	}
	var p SeedPayload
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, fmt.Errorf("decode seed payload: %w", err)
	}
	return &p, nil
}

// Invalidate deletes a token once its session reaches a terminal state.
func (s *TokenStore) Invalidate(ctx context.Context, token string) error {
	cmd := s.vk.B().Del().Key(seedKey(token)).Build()
	if err := s.vk.Do(ctx, cmd).Error(); err != nil {
		return fmt.Errorf("invalidate seed token: %w", err)
	}
	return nil
}

// Extend resets a token's expiry to ttl from now (EXPIRE).
func (s *TokenStore) Extend(ctx context.Context, token string, ttl time.Duration) error {
	cmd := s.vk.B().Expire().Key(seedKey(token)).Seconds(int64(ttl / time.Second)).Build()
	if err := s.vk.Do(ctx, cmd).Error(); err != nil {
		return fmt.Errorf("extend seed token: %w", err)
	}
	return nil
}

// Update replaces a live token's payload, keeping its TTL (SET XX KEEPTTL).
func (s *TokenStore) Update(ctx context.Context, token string, p SeedPayload) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("marshal seed payload: %w", err)
	}
	cmd := s.vk.B().Set().Key(seedKey(token)).Value(string(raw)).Xx().Keepttl().Build()
	if err := s.vk.Do(ctx, cmd).Error(); err != nil {
		return fmt.Errorf("update seed token: %w", err)
	}
	return nil
}

// usesAutoinstall reports whether the session boots the Ubuntu installer, the
// only one that reads the /boot/seed documents. Tokens issued before OS
// families existed carry none.
func (p *SeedPayload) usesAutoinstall() bool {
	return p.OSFamily == "" || p.OSFamily == string(biz.OSUbuntu)
}
