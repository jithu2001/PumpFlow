# Deployment notes (preview only)

**Do not deploy this preview for real station operations.** Core requirements, security review, and operational validation remain unfinished; see the README. The files in `deploy/` are starting examples for a later deployment, not a production approval.

## Build and database migration

Build on a trusted machine with Go and Node.js: `make build`. The resulting `pumpflow` binary embeds the frontend and migration SQL; Node.js is not needed on the target. Use a dedicated PostgreSQL database and role, restrict network access, and configure TLS for database traffic when it crosses a network. Back up the database before upgrading, copy the new binary to the server, and run `DATABASE_URL=... ./pumpflow migrate` once with a role that can apply the migrations. Migrations record their version and take an advisory lock. Review and test migrations on a restore before upgrading a real system; the current migration set is still evolving.

Provision the first administrator using `./pumpflow bootstrap-admin` with the environment variables described in the README. Do not leave the bootstrap password in the service environment, command history, or a world-readable file. Subsequent starts use `./pumpflow serve`.

## Example systemd and HTTPS setup

The service example assumes a restricted `pumpflow` Unix user, executable at `/opt/pumpflow/pumpflow`, and root-controlled `/etc/pumpflow/pumpflow.env` containing `PUMPFLOW_ENV=production`, `DATABASE_URL`, `LISTEN_ADDR=127.0.0.1:8080`, and `COOKIE_SECURE=true`. The service unit forces production mode, which requires a loopback listener, secure cookies, and an explicitly trusted local reverse proxy; it refuses unsafe startup configuration. `PUMPFLOW_DB_MAX_CONNS` defaults to 10 per process and can be set between 1 and 100; size the total across all instances to fit PostgreSQL. When nginx is the only process allowed to connect directly, `TRUSTED_PROXY_CIDRS=127.0.0.1/32,::1/128` allows the application to derive client addresses from its forwarded chain. Trust only proxy networks you control. In development, leaving this variable empty ignores forwarded headers; production requires a trusted local proxy. The example nginx configuration terminates HTTPS and proxies to localhost. Provision certificates and a real hostname independently, review all configuration, then validate with `nginx -t` and systemd's usual status/logging tools.

Authentication attempts are rate-limited in PostgreSQL across application restarts and instances; the nginx example adds an edge limit for login traffic. Validate the trusted proxy chain and tune rate limits for the station network. Configure monitoring and alerting for the service, database, backups, disk space and TLS certificate expiry before use.

## Backup and restore rehearsal

For a PostgreSQL database, use a dedicated backup role and store backups encrypted with restricted access. An example custom-format backup is `pg_dump --format=custom --file=pumpflow.dump "$DATABASE_URL"`. Verify the backup by restoring it to a **new, disposable** database with `pg_restore --dbname="$RESTORE_DATABASE_URL" pumpflow.dump`, then exercise the application against that database. Set `RESTORE_DATABASE_URL` explicitly to the disposable target; never point a restore test at the live database. Maintain off-host copies and test recovery regularly. Protect connection URLs and backup files as secrets.

## Before the client goes live

- Test the production configuration in a staging environment with the actual hostname, HTTPS certificate, proxy chain and database connection. Validate the service and nginx configuration and monitor the health endpoint.
- Rehearse backup and restore with the client’s real recovery target, keep an encrypted off-host copy, and verify the restored application before scheduling upgrades. A binary built against an older migration sequence will refuse to serve a newer database; plan a forward fix or restore from the pre-upgrade backup.
- Have station staff and management accept-test check-in, checkout, test litres, prices, late shifts, reading mismatches, corrections and recovery from network interruptions on their own devices. PumpFlow does not work offline.
- Complete an independent security review, arrange operating-system and dependency updates, and establish monitoring, incident response and support ownership before handling real client data.
