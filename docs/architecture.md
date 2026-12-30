# PumpFlow implementation plan and API

PumpFlow is a modular monolith: HTTP handlers authenticate and validate requests, domain services own transactions, and PostgreSQL enforces invariants. Store meter values as integer millilitres and timestamps as `timestamptz`; display times in Asia/Kolkata. Never delete operational records. A nozzle session snapshots its product and submitted readings; effective readings can change only through an audited correction.

Delivery order:
1. Database schema and migrations; configuration, logging, and health.
2. Authentication and roles; product, nozzle, staff, and shift administration.
3. Arrival, transactional check-in and checkout; concurrency and idempotency tests.
4. Correction preview/confirmation, reset/replacement workflow, notifications, and audit.
5. Dashboards, reporting and CSV exports; responsive React frontend.
6. Integration tests, deployment documentation, and embedded production build.

API uses JSON under `/api`, with cookie sessions and a CSRF token for mutations. Errors have an `error` message and a suitable HTTP status. Administrative endpoints require an admin session; personal endpoints derive the employee from the session, never from an untrusted user ID. State changes use transactions and idempotency keys where appropriate. Dates use ISO 8601; meter readings are decimal strings representing litres at up to three decimal places.

Proposed endpoints: `/api/auth/{login,logout,me}`, `/api/products`, `/api/nozzles`, `/api/staff`, `/api/work-hours`, `/api/shifts`, `/api/assignments`, `/api/arrival`, `/api/attendance/{current,check-in,check-out,history}`, `/api/corrections/{preview,confirm}`, `/api/meter-events`, `/api/reports/*`, `/api/notifications`, `/api/audit`, and `/api/settings`. Their implementation status is documented in README; this list is a design, not a claim that every endpoint exists.

To prevent races, attendance operations lock the employee row first and nozzle rows in ascending ID order, then inspect active sessions and current readings. A partial unique index independently enforces one active session per employee and nozzle. Corrections lock the nozzle and its adjacent sessions, validate the chain, and write both boundary changes and audit records in the same transaction. Reset events must form an explicit new meter epoch rather than entering negative sales.

Confirmed policy: arrival is the successful check-in time; an assignment is selected automatically from 30 minutes before it starts until its end, preferring an unused already-started assignment, an unused upcoming assignment, then a continuing assignment. A continuing overnight assignment may contain multiple attendance sessions. Overtime is time actually worked beyond the scheduled duration; an assignment counts as completed for attendance consistency only after its full scheduled duration has been worked. A session continuing past local midnight is flagged for admin review and remains eligible for checkout. Sales reporting attributes confirmed nozzle-session sales to the local check-in date; late checkout across midnight remains visible for review.

Admin work-hours reports sum actual attendance durations within the selected local day, week, or month, including active sessions through the report timestamp. An optional shift filter uses the assignment recorded at check-in; sessions without one can be viewed separately.
