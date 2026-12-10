CREATE OR REPLACE FUNCTION api.increment_counter(amount bigint)
RETURNS bigint
LANGUAGE sql
AS $$
    UPDATE api.counter
    SET value = value + amount
    WHERE id = 1
    RETURNING value
$$;
