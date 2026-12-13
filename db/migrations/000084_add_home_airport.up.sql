-- Optional user-chosen home airport; NULL falls back to the most-visited airport.
ALTER TABLE users ADD COLUMN home_airport VARCHAR(16);
