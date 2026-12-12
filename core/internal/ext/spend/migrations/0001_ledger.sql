CREATE TABLE ext_spend_limits (
    service TEXT PRIMARY KEY,
    currency TEXT NOT NULL CHECK(length(currency) = 3),
    micros INTEGER NOT NULL CHECK(micros >= 0),
    period TEXT NOT NULL CHECK(period = 'day')
) STRICT;

CREATE TABLE ext_spend_charges (
    id INTEGER PRIMARY KEY,
    service TEXT NOT NULL,
    tool TEXT NOT NULL,
    call_id TEXT NOT NULL,
    day TEXT NOT NULL,
    currency TEXT NOT NULL CHECK(length(currency) = 3),
    micros INTEGER NOT NULL CHECK(micros >= 0),
    source TEXT NOT NULL CHECK(source IN ('declared', 'reported'))
) STRICT;

CREATE INDEX ext_spend_charges_day ON ext_spend_charges(service, day, currency);
