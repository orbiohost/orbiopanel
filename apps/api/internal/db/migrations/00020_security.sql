-- +goose Up
-- Security centre (PLAN P3-D4, P3-D7, Phase 3 step 5): the firewall's
-- settings (one row) and blocked addresses. The agent's nftables table is
-- rebuilt from these rows.
CREATE TABLE firewall_settings (
  id          boolean PRIMARY KEY DEFAULT true CHECK (id),
  enabled     boolean NOT NULL DEFAULT false,
  tcp_ports   integer[] NOT NULL DEFAULT '{53,80,443}'
                CHECK (cardinality(tcp_ports) <= 100 AND 0 < ALL (tcp_ports) AND 65536 > ALL (tcp_ports)),
  udp_ports   integer[] NOT NULL DEFAULT '{53,443}'
                CHECK (cardinality(udp_ports) <= 100 AND 0 < ALL (udp_ports) AND 65536 > ALL (udp_ports)),
  applied_at  timestamptz,
  apply_error text CHECK (length(apply_error) <= 500),
  updated_at  timestamptz NOT NULL DEFAULT now()
);
INSERT INTO firewall_settings DEFAULT VALUES;

CREATE TABLE firewall_blocks (
  id         uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  cidr       cidr NOT NULL UNIQUE,
  reason     text NOT NULL DEFAULT '' CHECK (length(reason) <= 200),
  created_by uuid REFERENCES users (id) ON DELETE SET NULL,
  expires_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX firewall_blocks_expires_idx ON firewall_blocks (expires_at) WHERE expires_at IS NOT NULL;
CREATE INDEX login_events_created_idx ON login_events (created_at);

GRANT SELECT, INSERT, UPDATE, DELETE ON firewall_settings, firewall_blocks TO orbio_app;

-- +goose Down
DROP INDEX login_events_created_idx;
DROP TABLE firewall_blocks;
DROP TABLE firewall_settings;
