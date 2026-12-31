# Security review — 31 December 2026

This is an internal review performed during development. It is not an independent penetration test, a certification, or a guarantee that the application is secure. The assessment was limited to the repository, targeted automated tests, dependency scans, and read-only checks of the configured server. It did not include destructive testing, a third-party assessment, or a complete operating-system and container audit.

## Findings addressed

- **Meter-operation error disclosure:** Unexpected errors other than PostgreSQL server errors and context cancellation were previously returned to clients. A network or connection error could therefore disclose internal diagnostics. Meter validation errors are now explicitly marked as safe, while unexpected errors are logged server-side and receive a generic HTTP 500 response. Tests cover both paths.
- **Initial administrator password file:** After the operator confirmed that the initial password had been changed, the root-only initial-password file was removed from the server. The current password was not read or changed during this review.
- **Authorization regression coverage:** An integration test now checks that anonymous users and staff cannot access each administrator-only API operation. This supplements the existing CSRF, session-revocation, and staff-visibility tests.

## Checks performed

- Go vulnerability scanning and npm audit reported no known vulnerabilities at the time of the review. These checks cannot detect unknown vulnerabilities or application logic flaws.
- Go race and PostgreSQL integration tests passed against a disposable local database, including the administrator-route authorization matrix. A browser test exercised desktop and mobile check-in, checkout, corrections, retries and accessibility checks against a separate disposable database.
- The deployed application listens on loopback, serves HTTPS through nginx, uses secure session cookies and has database-backed login throttling. Its PostgreSQL role has no superuser, role-creation, database-creation, replication or bypass-RLS privileges, and could not connect to the other existing databases when checked.
- The server configuration and application environment files are restricted to root. SSH password authentication is disabled; root access by SSH key remains enabled. The database is bound to localhost.

## Outstanding risks and next steps

1. **Independent review remains required.** Arrange a review by a qualified assessor who was not involved in development, with an agreed scope and authorization. Remediate and retest their findings before real station operations.
2. **Administrator authentication has no MFA.** Publicly accessible administrative accounts rely on passwords, session controls, and rate limiting. Introduce a reviewed MFA or identity-provider solution with an operator recovery procedure, and test it before relying on it.
3. **Backups are not off-server.** The daily backup is stored on the same VM, unencrypted at the application level, and readable by root. Set up encrypted off-server copies, access controls, monitoring, and periodic restore rehearsals. Local backups do not protect against loss or compromise of the VM.
4. **Alerting and response need an owner.** Set up and exercise monitoring for application and database availability, failed backups, disk capacity, certificate renewal and suspicious sign-in activity. Establish a patching and incident response process.
5. **Shared infrastructure is a trust boundary.** WholeFlow and PumpFlow share the VM, nginx, Docker host and PostgreSQL server. A host-level compromise or resource exhaustion can affect both applications even though their databases and roles are separate. Review isolation and capacity for the client's needs.
6. **Availability of account recovery:** The per-account login limit can be deliberately exhausted to temporarily prevent sign-in. Ensure that legitimate administrators have a documented, tested recovery and escalation process; avoid weakening brute-force protection without a replacement.
7. **Operational acceptance:** Test station workflows on the actual devices, including handovers, corrections, prices, test litres, interrupted connections, restore, and recovery. The application does not work offline.
