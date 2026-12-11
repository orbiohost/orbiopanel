-- name: ListDNSZones :many
SELECT z.*, (SELECT count(*) FROM dns_records r WHERE r.zone_id = z.id)::int AS records
FROM dns_zones z WHERE z.account_id = @account_id ORDER BY z.name;

-- name: ListAccountDNSZoneNames :many
SELECT name FROM dns_zones WHERE account_id = @account_id;

-- name: GetDNSZone :one
SELECT * FROM dns_zones WHERE id = @id;

-- name: LockDNSZone :one
SELECT * FROM dns_zones WHERE id = @id FOR UPDATE;

-- name: CountDNSZones :one
SELECT count(*) FROM dns_zones WHERE account_id = @account_id;

-- DNSZoneOverlap finds a zone of another account that is the name itself, a
-- parent of it or below it: one account may not take over another's names.
-- name: DNSZoneOverlap :one
SELECT EXISTS (
  SELECT 1 FROM dns_zones
  WHERE account_id <> @account_id
    AND (name = @name::citext OR @name::citext LIKE ('%.' || name) OR name LIKE ('%.' || @name::citext))
);

-- name: CreateDNSZone :one
INSERT INTO dns_zones (account_id, name) VALUES (@account_id, @name) RETURNING *;

-- name: TouchDNSZone :exec
UPDATE dns_zones SET updated_at = now() WHERE id = @id;

-- name: SetDNSZoneDNSSEC :one
UPDATE dns_zones SET dnssec = @dnssec WHERE id = @id RETURNING *;

-- name: DeleteDNSRecordsOfZone :exec
DELETE FROM dns_records WHERE zone_id = @zone_id;

-- name: DeleteDNSZone :exec
DELETE FROM dns_zones WHERE id = @id;

-- name: ListDNSRecords :many
SELECT * FROM dns_records WHERE zone_id = @zone_id ORDER BY name, type, priority NULLS FIRST, content;

-- name: GetDNSRecord :one
SELECT * FROM dns_records WHERE id = @id AND zone_id = @zone_id;

-- name: CountDNSRecords :one
SELECT count(*) FROM dns_records WHERE zone_id = @zone_id;

-- name: CreateDNSRecord :one
INSERT INTO dns_records (zone_id, name, type, content, ttl, priority)
VALUES (@zone_id, @name, @type, @content, @ttl, @priority)
RETURNING *;

-- name: UpdateDNSRecord :one
UPDATE dns_records SET name = @name, type = @type, content = @content, ttl = @ttl, priority = @priority
WHERE id = @id AND zone_id = @zone_id
RETURNING *;

-- name: DeleteDNSRecord :exec
DELETE FROM dns_records WHERE id = @id AND zone_id = @zone_id;
