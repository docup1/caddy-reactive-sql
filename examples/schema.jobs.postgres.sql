CREATE TABLE demo_games (
    id bigint PRIMARY KEY,
    state text NOT NULL,
    deadline_at timestamptz NOT NULL
);

INSERT INTO demo_games (id, state, deadline_at) VALUES
    (1, 'active', CURRENT_TIMESTAMP + interval '10 seconds'),
    (2, 'active', CURRENT_TIMESTAMP + interval '20 seconds');
