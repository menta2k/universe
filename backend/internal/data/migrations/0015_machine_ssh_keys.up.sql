-- SSH public keys for one machine, added at install time to its profile's keys.
ALTER TABLE machines
    ADD COLUMN ssh_authorized_keys text[] NOT NULL DEFAULT '{}';
