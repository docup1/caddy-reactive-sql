CREATE SCHEMA IF NOT EXISTS api;

CREATE TABLE IF NOT EXISTS api.counter (
    id integer PRIMARY KEY CHECK (id = 1),
    value bigint NOT NULL CHECK (value >= 0)
);

INSERT INTO api.counter (id, value) VALUES (1, 0) ON CONFLICT (id) DO NOTHING;
