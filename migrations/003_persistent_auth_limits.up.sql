CREATE TABLE auth_rate_limits (
 bucket_key text PRIMARY KEY,
 window_started timestamptz NOT NULL,
 attempts integer NOT NULL CHECK (attempts >= 0)
);
CREATE INDEX auth_rate_limits_expiry_idx ON auth_rate_limits(window_started);
