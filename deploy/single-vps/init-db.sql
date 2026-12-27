-- One-time database setup for a single VPS. Run as a PostgreSQL superuser.
-- Reads the runtime role password from the RUXBASE_APP_PASSWORD env variable.
-- Docker Compose runs it on the first start of an empty volume; on a host:
--   sudo --preserve-env=RUXBASE_APP_PASSWORD -u postgres psql -v ON_ERROR_STOP=1 < init-db.sql
\getenv app_password RUXBASE_APP_PASSWORD

CREATE ROLE ruxbase_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS
  PASSWORD :'app_password';

-- External RLS roles; without them Ruxbase would need CREATEROLE to create them.
CREATE ROLE ruxbase_anon NOLOGIN NOINHERIT;
CREATE ROLE ruxbase_authenticated NOLOGIN NOINHERIT;
CREATE ROLE ruxbase_api NOLOGIN NOINHERIT;
GRANT ruxbase_anon, ruxbase_authenticated, ruxbase_api TO ruxbase_app WITH INHERIT FALSE, SET TRUE;

CREATE DATABASE ruxbase OWNER ruxbase_app;
REVOKE CONNECT ON DATABASE ruxbase FROM PUBLIC;

\connect ruxbase
CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS pgcrypto;
