-- +goose Up
-- Phase 1b step 8: WordPress installs (PLAN P1-D8). One per site. The
-- admin password is never stored: the API shows it once.

CREATE TABLE wordpress_installs (
  id               uuid PRIMARY KEY DEFAULT orbio_uuidv7(),
  site_id          uuid NOT NULL UNIQUE REFERENCES sites (id) ON DELETE CASCADE,
  status           text NOT NULL CHECK (status IN ('installing', 'active', 'failed')),
  -- Where WordPress is: the site's document root when it was installed.
  path             text NOT NULL,
  version          text NOT NULL DEFAULT '',
  lscache_enabled  boolean NOT NULL DEFAULT false,
  admin_user       text NOT NULL,
  admin_email      text NOT NULL,
  -- The database and user the install made; kept if those are deleted.
  database_id      uuid REFERENCES customer_databases (id) ON DELETE SET NULL,
  db_user_id       uuid REFERENCES customer_db_users (id) ON DELETE SET NULL,
  -- Last WP-CLI read: {update_version, plugins[], themes[], lscache_active}.
  last_scan        jsonb,
  scanned_at       timestamptz,
  last_error       text,
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now()
);

GRANT SELECT, INSERT, UPDATE, DELETE ON wordpress_installs TO orbio_app;

-- +goose Down
DROP TABLE wordpress_installs;
