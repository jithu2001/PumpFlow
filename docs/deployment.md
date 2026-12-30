# Deployment notes (preview only)

**Do not deploy this preview for real station operations.** Core requirements, security review, and operational validation remain unfinished; see the README. The files in `deploy/` are starting examples for a later deployment, not a production approval.

## Build and database migration

Build on a trusted machine with Go and Node.js: `make build`. The resulting `pumpflow` binary embeds the frontend and migration SQL; Node.js is not needed on the target. Use a dedicated PostgreSQL database and role, restrict network access, and configure TLS for database traffic when it crosses a network. Back up the database before upgrading, copy the new binary to the server, and run `DATABASE_URL=... ./pumpflow migrate` once with a role that can apply the migrations. Migrations record their version and take an advisory lock. Review and test migrations on a restore before upgrading a real system; the current migration set is still evolving.

Provision the first administrator using `./pumpflow bootstrap-admin` with the environment variables described in the README. Do not leave the bootstrap password in the service environment, command history, or a world-readable file. Subsequent starts use `./pumpflow serve`.

## Example systemd and HTTPS setup

The service example assumes a restricted `pumpflow` Unix user, executable at `/opt/pumpflow/pumpflow`, and root-controlled `/etc/pumpflow/pumpflow.env` containing `DATABASE_URL`, `LISTEN_ADDR=127.0.0.1:8080`, and `COOKIE_SECURE=true`. When nginx is the only process allowed to connect directly, `TRUSTED_PROXY_CIDRS=127.0.0.1/32,::1/128` allows the application to derive client addresses from its forwarded chain. Trust only proxy networks you control; leave this variable empty to ignore forwarded headers. The example nginx configuration terminates HTTPS and proxies to localhost. Provision certificates and a real hostname independently, review all configuration, then validate with `nginx -t` and systemd's usual status/logging tools.

**Known limitation:** login rate limiting is local to one process and resets on restart. Validate the trusted proxy chain and add deployment-appropriate external rate limiting and monitoring before use.

## Backup and restore rehearsal

For a PostgreSQL database, use a dedicated backup role and store backups encrypted with restricted access. An example custom-format backup is `pg_dump --format=custom --file=pumpflow.dump "$DATABASE_URL"`. Verify the backup by restoring it to a **new, disposable** database with `pg_restore --dbname="$RESTORE_DATABASE_URL" pumpflow.dump`, then exercise the application against that database. Set `RESTORE_DATABASE_URL` explicitly to the disposable target; never point a restore test at the live database. Maintain off-host copies and test recovery regularly. Protect connection URLs and backup files as secrets.
