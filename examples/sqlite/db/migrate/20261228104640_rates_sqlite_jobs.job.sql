-- From job (23)
-- One row for each job.Rate. Times are microseconds since 1970, so both databases count alike.
CREATE TABLE grail_jobs_rates (
    name TEXT PRIMARY KEY,
    full_us INTEGER NOT NULL, -- When nothing taken counts any more.
    retry_us INTEGER NOT NULL, -- The time given to the last refused job.
    wait_us INTEGER NOT NULL -- The answer to the last caller: 0 to go on, -1 to ask again.
) STRICT, WITHOUT ROWID;

---- create above / drop below ----

DROP TABLE grail_jobs_rates;
