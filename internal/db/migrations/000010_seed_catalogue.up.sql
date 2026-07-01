-- Seed catalogue reference data so the public read/quote endpoints return real
-- results before the admin CRUD surface exists. This is a stopgap: once staff
-- can manage the catalogue, real data supersedes these rows. Fees are in paise
-- (INR). Kept intentionally small (4 destinations).

INSERT INTO destinations (country_code, display_name, image_url, description, popularity_rank) VALUES
  ('FRA', 'France',                'https://cdn.example.com/destinations/fra.jpg', 'Schengen visas for tourism and business travel to France.', 1),
  ('USA', 'United States',         'https://cdn.example.com/destinations/usa.jpg', 'B1/B2 visitor visas for the United States.',                2),
  ('ARE', 'United Arab Emirates',  'https://cdn.example.com/destinations/are.jpg', 'Short-stay tourist visas for the UAE.',                     3),
  ('THA', 'Thailand',              'https://cdn.example.com/destinations/tha.jpg', 'Tourist visas for Thailand.',                               4);

INSERT INTO visa_types (country_code, code, display_name, description, default_processing_days) VALUES
  ('FRA', 'tourist',  'Schengen Tourist',  'Short-stay Schengen visa for tourism.',      15),
  ('FRA', 'business', 'Schengen Business',  'Short-stay Schengen visa for business.',     10),
  ('USA', 'tourist',  'B2 Visitor',         'Visitor visa for tourism and medical.',      30),
  ('USA', 'business', 'B1 Visitor',         'Visitor visa for business travel.',          30),
  ('ARE', 'tourist',  'UAE Tourist',        '30-day tourist visa for the UAE.',            5),
  ('THA', 'tourist',  'Thailand Tourist',   'Single-entry tourist visa for Thailand.',     7);

-- Base pricing: normal + express, each for adult + minor, on every seeded visa
-- type. Uses NULL validity_label/entry_type ("applies to all") in v1.
INSERT INTO pricing_matrix (visa_type_id, processing_speed, applicant_age_band, service_fee_paise, embassy_fee_paise)
SELECT vt.id, p.speed::processing_speed, p.age::age_band, p.service, p.embassy
FROM visa_types vt
CROSS JOIN (VALUES
  ('normal',  'adult', 200000, 850000),
  ('normal',  'minor', 100000, 500000),
  ('express', 'adult', 500000, 850000),
  ('express', 'minor', 300000, 500000)
) AS p(speed, age, service, embassy)
WHERE vt.country_code IN ('FRA', 'USA', 'ARE', 'THA');

-- A group discount on France Tourist, to exercise the discount path at quote
-- time: 10% off the service fee when 3+ applicants are on one booking.
UPDATE pricing_matrix pm
SET min_applicants_for_group_discount = 3, group_discount_percent = 10
FROM visa_types vt
WHERE pm.visa_type_id = vt.id AND vt.country_code = 'FRA' AND vt.code = 'tourist';
