-- Deleting the seeded visa types cascades to their pricing_matrix rows.
DELETE FROM visa_types WHERE country_code IN ('FRA', 'USA', 'ARE', 'THA');
DELETE FROM destinations WHERE country_code IN ('FRA', 'USA', 'ARE', 'THA');
