CREATE TABLE review_dataset (
    digest TEXT PRIMARY KEY,
    payload BLOB NOT NULL
) STRICT;

CREATE TABLE household_review (
    scenario_id TEXT NOT NULL REFERENCES scenario(id),
    as_of TEXT NOT NULL,
    history_digest TEXT NOT NULL REFERENCES review_dataset(digest),
    report BLOB NOT NULL,
    PRIMARY KEY (scenario_id, as_of)
) STRICT;
