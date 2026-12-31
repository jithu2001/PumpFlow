# PumpFlow

PumpFlow is an **incomplete development preview**, not a production-ready petrol pump system. Do not use it to run a station or hold real employee or sales data yet. Some requested functionality and production checks remain outstanding. See the status below before evaluating the implementation.

## What is implemented

- PostgreSQL schema and embedded, versioned migrations; integer millilitre readings and UTC timestamps.
- Initial admin bootstrap, bcrypt password hashes, expiring database-backed sessions, HttpOnly session cookies, CSRF checks, login throttling, disabled-account checks, and admin authorization on privileged endpoints. Staff and admins can open their account from the profile at the bottom of the sidebar and change their own password after verifying the current password; other sessions are revoked. Password fields have show/hide controls.
- Create, edit, enable and disable products, nozzles, staff and shifts; reset staff passwords; assign and cancel unused shifts through a monthly calendar; and view staff duty status and nozzle history. Active employees cannot be disabled, and occupied nozzles cannot be disabled or remapped.
- Atomic multi-nozzle check-in and checkout with row locks, active-session uniqueness constraints, expected opening checks, all-or-nothing validation, and request idempotency keys. Checkout accepts optional test litres per nozzle and an optional price per product; its review shows net product sales and calculated amounts before explicit confirmation without requiring the readings to be entered twice. Test fuel is deducted from reported sales. Check-in matches an eligible assignment from 30 minutes before its start, and an overnight shift can continue in a new session after midnight.
- Staff enter their own meter readings without being shown confirmed or opening values; reading histories and exports are available to admins. Staff responses also conceal readings in earlier correction notifications.
- Late arrivals, a configurable grace period, time worked, overtime after the full scheduled duration, and admin review for sessions continuing past local midnight. Sales are attributed to the Asia/Kolkata date of check-in.
- The administrator header shows notifications and unread counts on every page, with links to nozzle review and controls to mark updates as read.
- Opening-reading mismatches block check-in and offer an optional request to administrators for manual verification. The nozzle page shows recent requests and lets admins correct the last employee’s closing reading, with a sales impact preview.
- Admin correction preview and confirmation, preservation of submitted readings, audited effective-reading changes, propagation to the next session, notification for an active next session, and stale-preview rejection. Reset/replacement events are separate, audited, and blocked while a nozzle is in use.
- Admin work-hours totals by day, week or month, optionally filtered by shift or unassigned sessions, with CSV export. Sessions are counted within the selected local period and active time is included through the report timestamp.
- Confirmed-sales totals and daily, weekly, monthly, product, employee, nozzle and shift analytics, date/entity filters, staff performance, product-wise staff rankings, and CSV exports for sales, attendance, performance, readings and corrections. Ongoing nozzle sessions are excluded from confirmed sales.
- Responsive React interface using Tailwind, shadcn-style primitives and Recharts; a health endpoint, structured logs, graceful shutdown, and an embedded frontend build. sqlc-generated code is used for authentication and initial-admin lookup; most feature queries currently use pgx directly.

## Still required before production use

The project **does not yet meet** the requested production scope. In particular:

- Assignment times cannot be edited in place; cancel an unused assignment and create another. History and audit screens load records in pages; the assignment list and some other lists are limited to 500 entries, although the calendar queries its displayed month. Date-filter controls for every export and a fuller audit/details workflow are still needed.
- Staff do not record arrival until check-in succeeds, as requested. Consequently the system cannot currently count pending handovers or distinguish waiting for a nozzle from late arrival. The first matched shift session determines scheduled punctuality; grace settings apply to historical reports as well as new sessions. An assignment counts as complete for attendance consistency only after its full scheduled duration has been worked and no session remains active.
- Corrections at a reset/replacement boundary preserve the original event reading and adjust its effective previous reading without changing the new meter epoch. Retried corrections with the same idempotency key replay the original response. The full reset and correction workflows need further operational review.
- Most database access is written directly with pgx rather than generated by sqlc. A broader security review, assistive-technology and end-to-end coverage beyond the automated smoke checks, environment-specific backup/restore rehearsal, and production deployment validation are outstanding. A local backup was restored to a disposable database during development. Authentication throttling is shared through PostgreSQL; configure `TRUSTED_PROXY_CIDRS` correctly behind a proxy and validate edge rate limiting and monitoring for the deployment environment.
- Working examples of systemd, reverse-proxy and backup instructions are provided in [deployment notes](docs/deployment.md), but they have not been validated in a production environment.

The agreed rules are: arrival is the successful check-in time; an eligible assignment is matched automatically from 30 minutes before its start; overtime starts after the full scheduled duration has been worked; attendance completion also requires those full hours; a session continuing past local midnight is flagged for administrator review; and confirmed sales are attributed to the worker's local check-in date. The work-hours shift filter uses the assignment recorded at check-in; sessions without one remain unassigned. During overlapping assignments, an unused already-started shift takes priority, followed by an unused upcoming shift, then a continuing assignment. `docs/architecture.md` records the architecture and delivery plan.

## Local development

Requires Go, Node.js/npm (build time only), and PostgreSQL. The resulting binary embeds the built frontend and does not require Node.js at runtime. Use a dedicated **disposable** database while this is a preview.

```sh
cp .env.example .env
# Configure DATABASE_URL for your local disposable database and export it.
export DATABASE_URL='postgres://pumpflow:password@127.0.0.1:5432/pumpflow_dev?sslmode=disable'
make build
./pumpflow migrate
# Set these in the environment only for this one-time operation.
export PUMPFLOW_ADMIN_NAME='Station Admin'
export PUMPFLOW_ADMIN_USERNAME='stationadmin'
read -r -s -p 'Initial admin password (at least 12 characters): ' PUMPFLOW_ADMIN_PASSWORD
printf '\n'
export PUMPFLOW_ADMIN_PASSWORD
./pumpflow bootstrap-admin
unset PUMPFLOW_ADMIN_NAME PUMPFLOW_ADMIN_USERNAME PUMPFLOW_ADMIN_PASSWORD
COOKIE_SECURE=false ./pumpflow
```

Open `http://127.0.0.1:8080`. `COOKIE_SECURE=false` is for local HTTP development only. The example `.env` is not loaded automatically. The bootstrap command refuses to create an admin if one already exists. The database role must have permission to create the schema objects during migration.

```sh
make test
# Frontend visibility and navigation tests (after npm dependencies are installed).
cd web && npm test && cd ..
# Integration tests create and remove isolated schemas inside this database.
TEST_DATABASE_URL='postgres://pumpflow:password@127.0.0.1:5432/pumpflow_test?sslmode=disable' make integration
```

A Chromium browser smoke test is available with `npm run test:browser`. It creates staff, nozzles, and attendance records, so run it **only** against a disposable local database and server. Set `PUMPFLOW_E2E_URL`, `PUMPFLOW_E2E_USER`, `PUMPFLOW_E2E_PASSWORD`, and `PUMPFLOW_E2E_ALLOW_MUTATIONS=1`; optionally set `PUMPFLOW_E2E_BROWSER` to the Chrome executable. CI starts an isolated test server and runs this workflow automatically.

The tests need permission to create and drop schemas in the specified disposable test database. Run `make generate` with sqlc v1.30.0 installed after changing generated queries; generated code is committed so sqlc is not required for the application build. Without `TEST_DATABASE_URL`, integration tests are skipped. For a race-enabled run use `TEST_DATABASE_URL=... go test -race ./...`.

## Meter integrity

Test litres returned to the tank are saved per nozzle and deducted from sales; product prices entered at checkout are saved with the nozzle sessions. Amounts are calculated from product-level net millilitres and price in paise per litre, rounded to the nearest paise. Earlier sessions retain zero test litres and no recorded price.

Meter values are accepted as non-negative decimal strings in litres with at most three decimal places and stored as integer millilitres. Opening values must equal the nozzle's confirmed reading. Check-in locks nozzle rows in ascending order and either claims all selected nozzles or none. Checkout validates every assigned reading before it closes sessions and releases nozzles in one transaction. An idempotency key is required for mutations in these workflows. Corrections preserve staff-submitted values and adjust the shared boundary with the following session under a nozzle lock; the preview must match the state at confirmation.

The service is still under development and these mechanisms alone do not establish production readiness.
