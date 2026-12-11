-- +goose Up
-- Phase 3 step 1: DNS zones and records (PLAN P3-D1, P3-D2). These rows are
-- the source of truth; each change is written to PowerDNS through its HTTP
-- API in the same transaction, so a refused change is not stored.

CREATE TABLE dns_zones (
  id         uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  account_id uuid NOT NULL REFERENCES hosting_accounts (id) ON DELETE CASCADE,
  -- Lower case, no trailing dot; checked by the API like any domain.
  name       citext NOT NULL UNIQUE CHECK (length(name) BETWEEN 3 AND 253),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX dns_zones_account_idx ON dns_zones (account_id, name);

CREATE TABLE dns_records (
  id         uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  zone_id    uuid NOT NULL REFERENCES dns_zones (id) ON DELETE CASCADE,
  -- Relative to the zone: '@' for the apex, else labels ('www', '*.dev').
  name       text NOT NULL CHECK (length(name) BETWEEN 1 AND 253),
  type       text NOT NULL CHECK (type IN ('A', 'AAAA', 'CNAME', 'MX', 'TXT', 'SRV', 'CAA', 'NS')),
  -- Normalised by the API (names fully qualified with a trailing dot).
  content    text NOT NULL CHECK (length(content) BETWEEN 1 AND 4096),
  ttl        integer NOT NULL CHECK (ttl BETWEEN 60 AND 86400),
  priority   integer CHECK (priority BETWEEN 0 AND 65535),
  CHECK ((type IN ('MX', 'SRV')) = (priority IS NOT NULL)),
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (zone_id, name, type, content)
);
CREATE INDEX dns_records_zone_idx ON dns_records (zone_id, name, type);

GRANT SELECT, INSERT, UPDATE, DELETE ON dns_zones, dns_records TO orbio_app;

-- +goose Down
DROP TABLE dns_records;
DROP TABLE dns_zones;
