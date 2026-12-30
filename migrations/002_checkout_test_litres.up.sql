ALTER TABLE nozzle_sessions
 ADD COLUMN test_ml bigint NOT NULL DEFAULT 0 CHECK (test_ml >= 0),
 ADD COLUMN price_paise_per_litre bigint CHECK (price_paise_per_litre >= 0),
 ADD CONSTRAINT test_not_more_than_dispensed CHECK (effective_closing_ml IS NULL OR test_ml <= effective_closing_ml - effective_opening_ml);
