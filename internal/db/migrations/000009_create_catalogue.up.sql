-- The public catalogue (spec §2.10, §3.4): a three-level hierarchy of
-- destinations → visa_types → pricing_matrix. These are read-only reference
-- data for applicants (browse + quote) and admin-managed later; there is no
-- account scoping. Money is stored in paise as bigint (never floats).

CREATE TYPE processing_speed AS ENUM ('normal', 'express', 'super_express');
CREATE TYPE entry_type       AS ENUM ('single', 'multiple');
CREATE TYPE age_band         AS ENUM ('adult', 'minor');

-- A country with one or more visa types on the platform. The natural ISO
-- 3166-1 alpha-3 country_code is the primary key (no surrogate uuid).
CREATE TABLE destinations (
  country_code     char(3) PRIMARY KEY,
  display_name     text NOT NULL,
  image_url        text,
  description      text,
  is_active        boolean NOT NULL DEFAULT true,
  popularity_rank  integer,
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_destinations_active_popular ON destinations(popularity_rank)
  WHERE is_active = true;

-- A specific visa category for a destination (e.g. tourist, business).
CREATE TABLE visa_types (
  id                      uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  country_code            char(3) NOT NULL REFERENCES destinations(country_code) ON DELETE RESTRICT,
  code                    text NOT NULL,
  display_name            text NOT NULL,
  description             text,
  requirements_markdown   text,
  default_processing_days integer NOT NULL,
  is_active               boolean NOT NULL DEFAULT true,
  created_at              timestamptz NOT NULL DEFAULT now(),
  updated_at              timestamptz NOT NULL DEFAULT now(),
  UNIQUE (country_code, code)
);

CREATE INDEX idx_visa_types_country ON visa_types(country_code) WHERE is_active = true;

-- One priced combination per (visa_type × speed × validity × entry × age).
-- A NULL on validity_label/entry_type means "applies to all" for that
-- dimension; age_band is always concrete (defaults to adult).
CREATE TABLE pricing_matrix (
  id                                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  visa_type_id                      uuid NOT NULL REFERENCES visa_types(id) ON DELETE CASCADE,
  processing_speed                  processing_speed NOT NULL,
  validity_label                    text,
  entry_type                        entry_type,
  applicant_age_band                age_band NOT NULL DEFAULT 'adult',
  service_fee_paise                 bigint NOT NULL CHECK (service_fee_paise >= 0),
  embassy_fee_paise                 bigint NOT NULL CHECK (embassy_fee_paise >= 0),
  min_applicants_for_group_discount integer,
  group_discount_percent            integer CHECK (
    group_discount_percent IS NULL
    OR (group_discount_percent >= 0 AND group_discount_percent <= 100)
  ),
  is_active                         boolean NOT NULL DEFAULT true,
  created_at                        timestamptz NOT NULL DEFAULT now(),
  updated_at                        timestamptz NOT NULL DEFAULT now()
);

-- One active row per pricing tuple. NULLS NOT DISTINCT (PG15+) makes NULL
-- validity_label/entry_type ("applies to all") collide as a single value —
-- cleaner than a COALESCE expression, which can't cast the enum to text in an
-- index (enum→text is not IMMUTABLE). Inactive (superseded) rows are excluded
-- so pricing history can coexist.
CREATE UNIQUE INDEX uq_pricing_matrix_tuple ON pricing_matrix (
  visa_type_id, processing_speed, validity_label, entry_type, applicant_age_band
) NULLS NOT DISTINCT WHERE is_active = true;

CREATE INDEX idx_pricing_matrix_visa_type ON pricing_matrix(visa_type_id)
  WHERE is_active = true;

CREATE TRIGGER trg_set_updated_at_destinations
  BEFORE UPDATE ON destinations
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_set_updated_at_visa_types
  BEFORE UPDATE ON visa_types
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_set_updated_at_pricing_matrix
  BEFORE UPDATE ON pricing_matrix
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();
