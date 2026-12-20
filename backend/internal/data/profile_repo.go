package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/menta2k/universe/backend/internal/biz"
)

// ProfileRepo is the pgx implementation of biz.ProfileRepo (US1 subset:
// create/get/list; full lifecycle arrives with US2).
type ProfileRepo struct {
	data *Data
}

func NewProfileRepo(d *Data) *ProfileRepo { return &ProfileRepo{data: d} }

const profileCols = `p.id, p.name, p.version, p.os_family, p.release, p.flatcar_version,
	p.install_disk, p.firewall_allow, p.butane_extra, p.storage_layout,
	p.network_config, p.packages, p.ssh_authorized_keys, coalesce(p.user_data_template,''),
	p.late_commands, p.kernel_cmdline_extra, p.keyboard_layout, p.keyboard_variant,
	p.locale, p.timezone, p.install_username, p.install_password_hash, p.default_dns,
	p.update_source, p.update_group, p.reboot_strategy, p.window_start, p.window_length,
	p.data_disk_enabled, p.data_fs, p.compose_version, p.compose_stacks,
	p.cloud_image_version, p.data_mount, p.guest_agent,
	p.created_at, p.updated_at,
	(SELECT count(*) FROM machines m WHERE m.profile_id = p.id)`

func scanProfile(row pgx.Row) (*biz.Profile, error) {
	var p biz.Profile
	var storage, network []byte
	err := row.Scan(&p.ID, &p.Name, &p.Version, &p.OSFamily, &p.Release, &p.FlatcarVersion,
		&p.InstallDisk, &p.FirewallAllow, &p.ButaneExtra, &storage,
		&network, &p.Packages, &p.SSHAuthorizedKeys, &p.UserDataTemplate,
		&p.LateCommands, &p.KernelCmdlineExtra, &p.KeyboardLayout, &p.KeyboardVariant,
		&p.Locale, &p.Timezone, &p.InstallUsername, &p.InstallPasswordHash, &p.DefaultDNS,
		&p.UpdateSource, &p.UpdateGroup, &p.RebootStrategy, &p.WindowStart, &p.WindowLength,
		&p.DataDiskEnabled, &p.DataFS, &p.ComposeVersion, &p.ComposeStacks,
		&p.CloudImageVersion, &p.DataMount, &p.GuestAgent,
		&p.CreatedAt, &p.UpdatedAt, &p.AssignedMachines)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, biz.ErrEntityNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scan profile: %w", err)
	}
	if p.OSFamily == biz.OSUbuntu {
		p.UbuntuRelease = biz.UbuntuRelease(p.Release)
	}
	if err := json.Unmarshal(storage, &p.StorageLayout); err != nil {
		return nil, fmt.Errorf("decode storage layout: %w", err)
	}
	if len(network) > 0 && string(network) != "{}" {
		if err := json.Unmarshal(network, &p.NetworkConfig); err != nil {
			return nil, fmt.Errorf("decode network config: %w", err)
		}
	}
	return &p, nil
}

func (r *ProfileRepo) GetByID(ctx context.Context, id string) (*biz.Profile, error) {
	return scanProfile(r.data.Pool.QueryRow(ctx,
		`SELECT `+profileCols+` FROM profiles p WHERE p.id = $1`, id))
}

func (r *ProfileRepo) List(ctx context.Context, page, pageSize int) ([]*biz.Profile, int64, error) {
	var total int64
	if err := r.data.Pool.QueryRow(ctx, `SELECT count(*) FROM profiles`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count profiles: %w", err)
	}
	p, size := normalizePage(page, pageSize)
	rows, err := r.data.Pool.Query(ctx,
		`SELECT `+profileCols+` FROM profiles p ORDER BY p.name LIMIT $1 OFFSET $2`,
		size, (p-1)*size)
	if err != nil {
		return nil, 0, fmt.Errorf("list profiles: %w", err)
	}
	defer rows.Close()
	var out []*biz.Profile
	for rows.Next() {
		pr, err := scanProfile(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, pr)
	}
	return out, total, rows.Err()
}

func (r *ProfileRepo) Create(ctx context.Context, p *biz.Profile) (*biz.Profile, error) {
	storage, err := json.Marshal(p.StorageLayout)
	if err != nil {
		return nil, fmt.Errorf("marshal storage layout: %w", err)
	}
	network, err := json.Marshal(orEmptyMap(p.NetworkConfig))
	if err != nil {
		return nil, fmt.Errorf("marshal network config: %w", err)
	}
	created, err := scanProfile(r.data.Pool.QueryRow(ctx,
		`INSERT INTO profiles (name, release, storage_layout, network_config,
		   packages, ssh_authorized_keys, user_data_template, late_commands, kernel_cmdline_extra,
		   keyboard_layout, keyboard_variant, locale, timezone, install_username, install_password_hash,
		   default_dns, os_family, flatcar_version, install_disk, firewall_allow, butane_extra,
		   update_source, update_group, reboot_strategy, window_start, window_length,
		   data_disk_enabled, data_fs, compose_version, compose_stacks,
		   cloud_image_version, data_mount, guest_agent)
		 VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7,''), $8, $9, $10, $11, $12, $13, $14, $15, $16,
		   $17::os_family, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $31, $32, $33)
		 RETURNING `+profileColsSelf,
		p.Name, releaseOfProfile(p), storage, network, orEmptySlice(p.Packages),
		p.SSHAuthorizedKeys, p.UserDataTemplate, orEmptySlice(p.LateCommands),
		p.KernelCmdlineExtra, defaultStr(p.KeyboardLayout, "us"), p.KeyboardVariant,
		defaultStr(p.Locale, "en_US.UTF-8"), p.Timezone,
		p.InstallUsername, p.InstallPasswordHash, orEmptySlice(p.DefaultDNS),
		string(familyOf(p)), p.FlatcarVersion, p.InstallDisk, orEmptySlice(p.FirewallAllow), p.ButaneExtra,
		string(p.UpdateSource), p.UpdateGroup, rebootOf(p), p.WindowStart, p.WindowLength,
		p.DataDiskEnabled, dataFSOf(p), p.ComposeVersion, orEmptySlice(p.ComposeStacks),
		p.CloudImageVersion, p.DataMount, p.GuestAgent))
	if err != nil {
		return nil, wrapConstraint(err, map[string]string{
			"profiles_name_key": "profile name already in use",
		})
	}
	return created, nil
}

// Update writes a new version and archives the prior state into
// profile_revisions, transactionally.
func (r *ProfileRepo) Update(ctx context.Context, p *biz.Profile) (*biz.Profile, error) {
	storage, err := json.Marshal(p.StorageLayout)
	if err != nil {
		return nil, fmt.Errorf("marshal storage layout: %w", err)
	}
	network, err := json.Marshal(orEmptyMap(p.NetworkConfig))
	if err != nil {
		return nil, fmt.Errorf("marshal network config: %w", err)
	}
	tx, err := r.data.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Snapshot the current row into revisions before overwriting.
	if _, err := tx.Exec(ctx,
		`INSERT INTO profile_revisions (profile_id, version, snapshot)
		 SELECT id, version, to_jsonb(profiles.*) FROM profiles WHERE id = $1`, p.ID); err != nil {
		return nil, fmt.Errorf("archive revision: %w", err)
	}
	updated, err := scanProfile(tx.QueryRow(ctx,
		`UPDATE profiles SET version = $2, release = $3,
		   storage_layout = $4, network_config = $5, packages = $6,
		   ssh_authorized_keys = $7, user_data_template = NULLIF($8,''),
		   late_commands = $9, kernel_cmdline_extra = $10,
		   keyboard_layout = $11, keyboard_variant = $12, locale = $13, timezone = $14,
		   install_username = $15, install_password_hash = $16, default_dns = $17,
		   flatcar_version = $18, install_disk = $19, firewall_allow = $20, butane_extra = $21,
		   update_source = $22, update_group = $23, reboot_strategy = $24, window_start = $25,
		   window_length = $26, data_disk_enabled = $27, data_fs = $28, compose_version = $29,
		   compose_stacks = $30, cloud_image_version = $31, data_mount = $32,
		   guest_agent = $33, updated_at = now()
		 WHERE id = $1 RETURNING `+profileColsSelf, profileUpdateArgs(p, storage, network)...))
	if err != nil {
		return nil, wrapConstraint(err, map[string]string{
			"profiles_name_key": "profile name already in use"})
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit profile update: %w", err)
	}
	return updated, nil
}

// profileUpdateArgs are Update's $1..$33, in column order.
func profileUpdateArgs(p *biz.Profile, storage, network []byte) []any {
	return []any{
		p.ID, p.Version, releaseOfProfile(p), storage, network,
		orEmptySlice(p.Packages), p.SSHAuthorizedKeys, p.UserDataTemplate,
		orEmptySlice(p.LateCommands), p.KernelCmdlineExtra,
		defaultStr(p.KeyboardLayout, "us"), p.KeyboardVariant,
		defaultStr(p.Locale, "en_US.UTF-8"), p.Timezone,
		p.InstallUsername, p.InstallPasswordHash, orEmptySlice(p.DefaultDNS),
		p.FlatcarVersion, p.InstallDisk, orEmptySlice(p.FirewallAllow), p.ButaneExtra,
		string(p.UpdateSource), p.UpdateGroup, rebootOf(p), p.WindowStart, p.WindowLength,
		p.DataDiskEnabled, dataFSOf(p), p.ComposeVersion, orEmptySlice(p.ComposeStacks),
		p.CloudImageVersion, p.DataMount, p.GuestAgent,
	}
}

// Delete removes a profile, mapping the FK RESTRICT violation to ErrProfileInUse.
func (r *ProfileRepo) Delete(ctx context.Context, id string) error {
	tag, err := r.data.Pool.Exec(ctx, `DELETE FROM profiles WHERE id = $1`, id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return biz.ErrProfileInUse
		}
		return fmt.Errorf("delete profile: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return biz.ErrEntityNotFound
	}
	return nil
}

// profileColsSelf is profileCols without the table alias, for RETURNING.
const profileColsSelf = `id, name, version, os_family, release, flatcar_version,
	install_disk, firewall_allow, butane_extra, storage_layout,
	network_config, packages, ssh_authorized_keys, coalesce(user_data_template,''),
	late_commands, kernel_cmdline_extra, keyboard_layout, keyboard_variant,
	locale, timezone, install_username, install_password_hash, default_dns,
	update_source, update_group, reboot_strategy, window_start, window_length,
	data_disk_enabled, data_fs, compose_version, compose_stacks,
	cloud_image_version, data_mount, guest_agent,
	created_at, updated_at, 0::bigint`

// familyOf defaults an unset family to Ubuntu (legacy callers).
func familyOf(p *biz.Profile) biz.OSFamily {
	if p.OSFamily == "" {
		return biz.OSUbuntu
	}
	return p.OSFamily
}

// releaseOfProfile prefers the generic release, falling back to the legacy
// Ubuntu release field.
func releaseOfProfile(p *biz.Profile) string {
	if p.Release != "" {
		return p.Release
	}
	return string(p.UbuntuRelease)
}

// defaultStr returns fallback when s is empty.
func defaultStr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

func orEmptyMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func orEmptySlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// rebootOf defaults an unset reboot strategy to reboot (the column default).
func rebootOf(p *biz.Profile) string {
	if p.RebootStrategy == "" {
		return string(biz.RebootAuto)
	}
	return string(p.RebootStrategy)
}

// dataFSOf defaults an unset data filesystem to ext4 (the column default).
func dataFSOf(p *biz.Profile) string {
	if p.DataFS == "" {
		return string(biz.DataFSExt4)
	}
	return string(p.DataFS)
}
