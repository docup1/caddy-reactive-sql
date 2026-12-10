CREATE OR REPLACE FUNCTION api.get_counter()
RETURNS TABLE(value bigint)
LANGUAGE sql
STABLE
AS $$
    SELECT api.counter.value
    FROM api.counter
    WHERE id = 1
$$;
