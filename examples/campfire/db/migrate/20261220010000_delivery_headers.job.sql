-- From job (17)
ALTER TABLE grail_jobs_deliveries
    ADD COLUMN headers TEXT CHECK (json_type(headers)='array');

---- create above / drop below ----

CREATE TEMP TABLE grail_jobs_header_guard (empty INTEGER CHECK (empty = 1));
INSERT INTO grail_jobs_header_guard
    SELECT NOT EXISTS (SELECT 1 FROM grail_jobs_deliveries WHERE headers IS NOT NULL);
DROP TABLE grail_jobs_header_guard;
ALTER TABLE grail_jobs_deliveries DROP COLUMN headers;
