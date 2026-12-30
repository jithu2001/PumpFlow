-- name: AdminExists :one
SELECT EXISTS(SELECT 1 FROM users WHERE role='admin');

-- name: GetUserForLogin :one
SELECT id, username, name, role, password_hash, enabled FROM users WHERE username=$1;

-- name: CreateSession :exec
INSERT INTO sessions(token_hash,user_id,csrf_hash,expires_at)
VALUES($1,$2,$3,now()+interval '12 hours');

-- name: GetSessionUser :one
SELECT u.id,u.username,u.name,u.role FROM sessions s JOIN users u ON u.id=s.user_id
WHERE s.token_hash=$1 AND s.expires_at>now() AND u.enabled;

-- name: SessionCSRFMatches :one
SELECT EXISTS(SELECT 1 FROM sessions WHERE token_hash=$1 AND csrf_hash=$2);

-- name: DeleteSession :exec
DELETE FROM sessions WHERE token_hash=$1;
