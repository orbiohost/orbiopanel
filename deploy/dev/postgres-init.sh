#!/bin/sh
# Creates the two Orbiopanel roles and the database (dev container first start only).
# Production runs the same SQL from deploy/sql/roles.sql via the installer.
set -eu
psql -v ON_ERROR_STOP=1 --username postgres \
  -v migrate_pw="$ORBIO_MIGRATE_PASSWORD" -v app_pw="$ORBIO_APP_PASSWORD" <<'SQL'
CREATE ROLE orbio_migrate LOGIN PASSWORD :'migrate_pw';
CREATE ROLE orbio_app LOGIN PASSWORD :'app_pw';
CREATE DATABASE orbiopanel OWNER orbio_migrate;
CREATE DATABASE orbiopanel_test OWNER orbio_migrate;
\c orbiopanel
REVOKE ALL ON SCHEMA public FROM PUBLIC;
GRANT USAGE ON SCHEMA public TO orbio_app;
CREATE EXTENSION IF NOT EXISTS citext;
\c orbiopanel_test
REVOKE ALL ON SCHEMA public FROM PUBLIC;
GRANT USAGE ON SCHEMA public TO orbio_app;
CREATE EXTENSION IF NOT EXISTS citext;
SQL
