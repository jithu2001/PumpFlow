CREATE TABLE users (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 username text NOT NULL UNIQUE CHECK (length(username) BETWEEN 3 AND 100),
 password_hash text NOT NULL,
 name text NOT NULL CHECK (length(trim(name)) > 0),
 role text NOT NULL CHECK (role IN ('admin','staff')),
 enabled boolean NOT NULL DEFAULT true,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE sessions (
 token_hash bytea PRIMARY KEY,
 user_id bigint NOT NULL REFERENCES users(id),
 csrf_hash bytea NOT NULL,
 expires_at timestamptz NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sessions_user_idx ON sessions(user_id);
CREATE INDEX sessions_expiry_idx ON sessions(expires_at);
CREATE TABLE products (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 name text NOT NULL UNIQUE CHECK (length(trim(name)) > 0),
 enabled boolean NOT NULL DEFAULT true,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE nozzles (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 identifier text NOT NULL UNIQUE CHECK (length(trim(identifier)) > 0),
 name text NOT NULL CHECK (length(trim(name)) > 0),
 product_id bigint NOT NULL REFERENCES products(id),
 initial_ml bigint NOT NULL CHECK (initial_ml >= 0),
 current_ml bigint NOT NULL CHECK (current_ml >= 0),
 enabled boolean NOT NULL DEFAULT true,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE shifts (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 name text NOT NULL UNIQUE,
 start_time time NOT NULL,
 end_time time NOT NULL,
 required_employees integer CHECK (required_employees > 0),
 enabled boolean NOT NULL DEFAULT true,
 CHECK (start_time <> end_time)
);
CREATE TABLE shift_assignments (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 user_id bigint NOT NULL REFERENCES users(id),
 shift_id bigint NOT NULL REFERENCES shifts(id),
 starts_at timestamptz NOT NULL,
 ends_at timestamptz NOT NULL CHECK (ends_at > starts_at),
 cancelled_at timestamptz,
 cancelled_by bigint REFERENCES users(id)
);
CREATE UNIQUE INDEX unique_active_assignment ON shift_assignments(user_id,shift_id,starts_at) WHERE cancelled_at IS NULL;
CREATE INDEX assignments_user_date_idx ON shift_assignments(user_id, starts_at);
CREATE TABLE arrivals (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 user_id bigint NOT NULL REFERENCES users(id),
 arrived_at timestamptz NOT NULL DEFAULT now(),
 consumed_at timestamptz
);
CREATE UNIQUE INDEX one_pending_arrival_per_user ON arrivals(user_id) WHERE consumed_at IS NULL;
CREATE TABLE attendance_sessions (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 user_id bigint NOT NULL REFERENCES users(id),
 arrival_id bigint REFERENCES arrivals(id),
 assignment_id bigint REFERENCES shift_assignments(id),
 check_in_at timestamptz NOT NULL DEFAULT now(),
 check_out_at timestamptz,
 requires_review boolean NOT NULL DEFAULT false,
 reviewed_at timestamptz,
 reviewed_by bigint REFERENCES users(id),
 CHECK (check_out_at IS NULL OR check_out_at >= check_in_at)
);
CREATE UNIQUE INDEX one_active_attendance_per_user ON attendance_sessions(user_id) WHERE check_out_at IS NULL;
CREATE INDEX attendance_assignment_idx ON attendance_sessions(assignment_id) WHERE assignment_id IS NOT NULL;
CREATE INDEX attendance_user_time_idx ON attendance_sessions(user_id, check_in_at);
CREATE TABLE nozzle_sessions (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 attendance_id bigint NOT NULL REFERENCES attendance_sessions(id),
 nozzle_id bigint NOT NULL REFERENCES nozzles(id),
 product_id bigint NOT NULL REFERENCES products(id),
 submitted_opening_ml bigint NOT NULL CHECK (submitted_opening_ml >= 0),
 effective_opening_ml bigint NOT NULL CHECK (effective_opening_ml >= 0),
 submitted_closing_ml bigint,
 effective_closing_ml bigint,
 opened_at timestamptz NOT NULL DEFAULT now(),
 closed_at timestamptz,
 CHECK ((closed_at IS NULL AND submitted_closing_ml IS NULL AND effective_closing_ml IS NULL) OR
        (closed_at IS NOT NULL AND submitted_closing_ml IS NOT NULL AND effective_closing_ml IS NOT NULL)),
 CHECK (effective_closing_ml IS NULL OR effective_closing_ml >= effective_opening_ml),
 UNIQUE(attendance_id, nozzle_id)
);
CREATE UNIQUE INDEX one_active_session_per_nozzle ON nozzle_sessions(nozzle_id) WHERE closed_at IS NULL;
CREATE INDEX nozzle_sessions_history_idx ON nozzle_sessions(nozzle_id, id);
CREATE INDEX nozzle_sessions_closed_idx ON nozzle_sessions(closed_at) WHERE closed_at IS NOT NULL;
CREATE TABLE meter_corrections (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 admin_id bigint NOT NULL REFERENCES users(id),
 nozzle_id bigint NOT NULL REFERENCES nozzles(id),
 session_id bigint NOT NULL REFERENCES nozzle_sessions(id),
 next_session_id bigint REFERENCES nozzle_sessions(id),
 original_closing_ml bigint NOT NULL,
 previous_closing_ml bigint NOT NULL,
 corrected_closing_ml bigint NOT NULL,
 previous_sales_ml bigint NOT NULL,
 corrected_sales_ml bigint NOT NULL,
 next_previous_sales_ml bigint,
 next_corrected_sales_ml bigint,
 reason text NOT NULL CHECK (length(trim(reason)) > 0),
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE meter_events (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 admin_id bigint NOT NULL REFERENCES users(id),
 nozzle_id bigint NOT NULL REFERENCES nozzles(id),
 event_type text NOT NULL CHECK (event_type IN ('reset','replacement')),
 previous_session_id bigint REFERENCES nozzle_sessions(id),
 previous_ml bigint NOT NULL CHECK (previous_ml >= 0),
 effective_previous_ml bigint NOT NULL CHECK (effective_previous_ml >= 0),
 new_ml bigint NOT NULL CHECK (new_ml >= 0),
 reason text NOT NULL CHECK (length(trim(reason)) > 0),
 created_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE meter_corrections ADD COLUMN next_event_id bigint REFERENCES meter_events(id);
CREATE TABLE notifications (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 user_id bigint NOT NULL REFERENCES users(id),
 message text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 read_at timestamptz
);
CREATE TABLE audit_logs (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 actor_id bigint REFERENCES users(id),
 action text NOT NULL,
 entity_type text NOT NULL,
 entity_id bigint,
 details jsonb NOT NULL DEFAULT '{}'::jsonb,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE settings (key text PRIMARY KEY, value jsonb NOT NULL);
CREATE TABLE idempotency_keys (
 user_id bigint NOT NULL REFERENCES users(id),
 key text NOT NULL,
 operation text NOT NULL,
 request_hash bytea NOT NULL,
 response jsonb NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(user_id, key)
);
