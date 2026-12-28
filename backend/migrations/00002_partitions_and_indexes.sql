-- +goose Up
CREATE TABLE messages_default PARTITION OF messages DEFAULT;

-- +goose StatementBegin
CREATE FUNCTION ensure_message_partition(year INT, month INT)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    start_date DATE := make_date(year, month, 1);
    end_date DATE := (start_date + INTERVAL '1 month')::date;
    partition_name TEXT := 'messages_' || to_char(start_date, 'YYYY_MM');
    -- UTC midnights are whole days from the epoch. Widen before multiplying.
    lower_id BIGINT := ((start_date - DATE '2026-01-01') * 86400000::bigint) << 22;
    upper_id BIGINT := ((end_date - DATE '2026-01-01') * 86400000::bigint) << 22;
BEGIN
    IF start_date < DATE '2026-01-01' OR upper_id <= lower_id OR lower_id < 0 THEN
        RAISE EXCEPTION 'Month outside Snowflake range: %', start_date;
    END IF;

    -- Serialize creation and keep concurrent writes out of the fallback during the move.
    LOCK TABLE ONLY messages IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (
        SELECT FROM pg_inherits
        WHERE inhparent = 'messages'::regclass AND inhrelid = to_regclass(partition_name)
    ) THEN
        RETURN;
    END IF;

    EXECUTE format('CREATE TABLE %I (LIKE messages INCLUDING CONSTRAINTS INCLUDING DEFAULTS)', partition_name);
    EXECUTE format('WITH moved AS (
        DELETE FROM messages_default WHERE id >= $1 AND id < $2 RETURNING *
    ) INSERT INTO %I SELECT * FROM moved', partition_name) USING lower_id, upper_id;
    EXECUTE format('ALTER TABLE messages ATTACH PARTITION %I FOR VALUES FROM (%s) TO (%s)',
                   partition_name, lower_id, upper_id);
END;
$$;
-- +goose StatementEnd

SELECT ensure_message_partition(y, m)
FROM generate_series(2026, 2029) AS y CROSS JOIN generate_series(1, 12) AS m;

CREATE INDEX idx_messages_channel_id_desc ON messages(channel_id, id DESC);
CREATE INDEX idx_memberships_user ON memberships(user_id, community_id);
CREATE INDEX idx_communities_public_category ON communities(category, name) WHERE is_public;

-- +goose Down
DROP INDEX idx_communities_public_category, idx_memberships_user, idx_messages_channel_id_desc;
DROP FUNCTION ensure_message_partition(INT, INT);

-- Include months added through the helper, but never silently discard live messages.
-- +goose StatementBegin
DO $$
DECLARE
    child REGCLASS;
BEGIN
    LOCK TABLE messages IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (SELECT FROM messages) THEN
        RAISE EXCEPTION 'Cannot remove partitions while messages exist';
    END IF;
    FOR child IN SELECT inhrelid FROM pg_inherits WHERE inhparent = 'messages'::regclass LOOP
        EXECUTE format('DROP TABLE %s', child);
    END LOOP;
END;
$$;
-- +goose StatementEnd
