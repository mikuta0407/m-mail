-- +goose Up

-- How a condition matches: 'contains' (the value is a substring of the
-- field), or, for header conditions only, 'exists' / 'not_exists' (the
-- header is present / absent; value is '').
ALTER TABLE mail_filter_conditions
  ADD COLUMN operator TEXT NOT NULL DEFAULT 'contains'
  CHECK (operator IN ('contains', 'exists', 'not_exists'));

-- +goose Down

ALTER TABLE mail_filter_conditions DROP COLUMN operator;
