-- +goose Up
-- Phase 2b step 7: Ruby apps (PLAN P2-D2, P2-D7).
ALTER TABLE apps DROP CONSTRAINT apps_runtime_check;
ALTER TABLE apps ADD CONSTRAINT apps_runtime_check CHECK (runtime IN ('node', 'python', 'ruby'));

-- +goose Down
-- Fails while Ruby apps exist: delete them first.
ALTER TABLE apps DROP CONSTRAINT apps_runtime_check;
ALTER TABLE apps ADD CONSTRAINT apps_runtime_check CHECK (runtime IN ('node', 'python'));
