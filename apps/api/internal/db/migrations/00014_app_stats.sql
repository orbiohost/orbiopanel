-- +goose Up
-- Phase 2a step 4: app stats. An app's points are the sum of its running
-- containers (CPU, memory, network, disk I/O) and of its domains' requests.
ALTER TABLE metric_points DROP CONSTRAINT metric_points_scope_check;
ALTER TABLE metric_points ADD CONSTRAINT metric_points_scope_check
  CHECK (scope IN ('host', 'account', 'site', 'app'));

-- +goose Down
DELETE FROM metric_points WHERE scope = 'app';
ALTER TABLE metric_points DROP CONSTRAINT metric_points_scope_check;
ALTER TABLE metric_points ADD CONSTRAINT metric_points_scope_check
  CHECK (scope IN ('host', 'account', 'site'));
