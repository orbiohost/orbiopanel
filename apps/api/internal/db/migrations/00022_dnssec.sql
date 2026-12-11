-- +goose Up
-- Phase 3 step 2: DNSSEC per zone (PLAN P3-D3). Off by default; PowerDNS
-- holds the keys and signs, this flag is what the panel wants it to do.
ALTER TABLE dns_zones ADD COLUMN dnssec boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE dns_zones DROP COLUMN dnssec;
