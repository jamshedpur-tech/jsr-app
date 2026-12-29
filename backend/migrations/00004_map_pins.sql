-- +goose Up
-- Platform-wide roles, independent of community role_bits. Bit 1 = map moderator.
-- Constant defaults are metadata-only in PostgreSQL 11+ (no table rewrite).
ALTER TABLE users ADD COLUMN platform_role SMALLINT NOT NULL DEFAULT 0;
ALTER TABLE reports ADD COLUMN map_pin_id BIGINT;
CREATE INDEX idx_reports_map_pin ON reports(map_pin_id) WHERE map_pin_id IS NOT NULL;

-- category stores jsr.v1.MapPinCategory numbers directly:
--   1=EVENT, 2=TRAFFIC_ADVISORY, 3=TOLL_INFRA, 4=UTILITY_ALERT.
-- removal_reason stores jsr.v1.MapPinRemovalReason:
--   0=live, 1=expired, 2=author, 3=moderator, 4=crowd_cleared.
-- Coordinates are integer microdegrees (no PostGIS), bounded to the Jamshedpur area.
-- Permanent means expires_at IS NULL, which holds exactly for TOLL_INFRA.
CREATE TABLE map_pins (
    id                BIGINT PRIMARY KEY,
    author_id         BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    client_nonce      UUID NOT NULL,
    category          SMALLINT NOT NULL CHECK (category BETWEEN 1 AND 4),
    title             TEXT NOT NULL CHECK (char_length(title) BETWEEN 1 AND 80),
    description       TEXT NOT NULL DEFAULT '' CHECK (char_length(description) <= 500),
    lat_e6            INTEGER NOT NULL CHECK (lat_e6 BETWEEN 22650000 AND 22920000),
    lng_e6            INTEGER NOT NULL CHECK (lng_e6 BETWEEN 86050000 AND 86380000),
    linked_channel_id BIGINT REFERENCES channels(id) ON DELETE SET NULL,
    starts_at         TIMESTAMPTZ,
    expires_at        TIMESTAMPTZ,
    confirm_count     INTEGER NOT NULL DEFAULT 0 CHECK (confirm_count >= 0),
    clear_count       INTEGER NOT NULL DEFAULT 0 CHECK (clear_count >= 0),
    version           BIGINT NOT NULL DEFAULT 1,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at        TIMESTAMPTZ,
    removal_reason    SMALLINT NOT NULL DEFAULT 0 CHECK (removal_reason BETWEEN 0 AND 4),
    CONSTRAINT map_pins_permanent_is_infra CHECK ((category = 3) = (expires_at IS NULL)),
    CONSTRAINT map_pins_removal_consistent CHECK ((deleted_at IS NULL) = (removal_reason = 0)),
    CONSTRAINT map_pins_starts_only_events CHECK (starts_at IS NULL OR category = 1)
);
CREATE UNIQUE INDEX idx_map_pins_nonce ON map_pins(author_id, client_nonce);
CREATE INDEX idx_map_pins_updated ON map_pins(updated_at);
CREATE INDEX idx_map_pins_live_expiry ON map_pins(expires_at)
    WHERE deleted_at IS NULL AND expires_at IS NOT NULL;
CREATE INDEX idx_map_pins_tombstones ON map_pins(deleted_at) WHERE deleted_at IS NOT NULL;

-- counted = FALSE for shadowbanned voters: stored so they see their own vote,
-- never added to map_pins counters.
CREATE TABLE map_pin_votes (
    pin_id     BIGINT NOT NULL REFERENCES map_pins(id) ON DELETE CASCADE,
    user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    value      SMALLINT NOT NULL CHECK (value IN (-1, 1)),
    counted    BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (pin_id, user_id)
);
CREATE INDEX idx_map_pin_votes_user ON map_pin_votes(user_id);

-- Permanent static infrastructure (TOLL_INFRA), authored by jsr_system (id 1, seeded in 00003).
-- Stable IDs in the epoch's first millisecond (node zero, sequence only).
-- Coordinates are approximate; verify against OpenStreetMap before release.
INSERT INTO map_pins (id, author_id, client_nonce, category, title, description,
                      lat_e6, lng_e6, expires_at, created_at, updated_at) VALUES
    (2001, 1, '00000000-0000-4000-8000-000000002001', 3, 'Kharkai Bridge',
     'Road bridge over the Kharkai river between Bistupur and Adityapur.', 22794200, 86167300, NULL,
     TIMESTAMPTZ '2026-01-01 00:00:00+00', TIMESTAMPTZ '2026-01-01 00:00:00+00'),
    (2002, 1, '00000000-0000-4000-8000-000000002002', 3, 'Kadma-Sonari Toll Bridge',
     'Toll crossing linking Kadma and Sonari.', 22814000, 86158000, NULL,
     TIMESTAMPTZ '2026-01-01 00:00:00+00', TIMESTAMPTZ '2026-01-01 00:00:00+00'),
    (2003, 1, '00000000-0000-4000-8000-000000002003', 3, 'Dobo Bridge & Roundabout',
     'Bridge over the Subarnarekha towards Dobo and the Chandil road.', 22834000, 86179000, NULL,
     TIMESTAMPTZ '2026-01-01 00:00:00+00', TIMESTAMPTZ '2026-01-01 00:00:00+00'),
    (2004, 1, '00000000-0000-4000-8000-000000002004', 3, 'Jubilee Park Main Gate',
     'Main entrance to Jubilee Park.', 22811000, 86192000, NULL,
     TIMESTAMPTZ '2026-01-01 00:00:00+00', TIMESTAMPTZ '2026-01-01 00:00:00+00'),
    (2005, 1, '00000000-0000-4000-8000-000000002005', 3, 'Sakchi Golchakkar',
     'Sakchi roundabout.', 22804000, 86203500, NULL,
     TIMESTAMPTZ '2026-01-01 00:00:00+00', TIMESTAMPTZ '2026-01-01 00:00:00+00'),
    (2006, 1, '00000000-0000-4000-8000-000000002006', 3, 'Bistupur Main Road',
     'Bistupur market and main road.', 22798500, 86185000, NULL,
     TIMESTAMPTZ '2026-01-01 00:00:00+00', TIMESTAMPTZ '2026-01-01 00:00:00+00'),
    (2007, 1, '00000000-0000-4000-8000-000000002007', 3, 'NIT Jamshedpur Main Gate',
     'Main gate of NIT Jamshedpur, Adityapur.', 22776700, 86144000, NULL,
     TIMESTAMPTZ '2026-01-01 00:00:00+00', TIMESTAMPTZ '2026-01-01 00:00:00+00'),
    (2008, 1, '00000000-0000-4000-8000-000000002008', 3, 'Tatanagar Junction',
     'Tatanagar railway station.', 22770000, 86203000, NULL,
     TIMESTAMPTZ '2026-01-01 00:00:00+00', TIMESTAMPTZ '2026-01-01 00:00:00+00')
ON CONFLICT DO NOTHING;

-- +goose Down
DROP TABLE map_pin_votes, map_pins;
DROP INDEX idx_reports_map_pin;
ALTER TABLE reports DROP COLUMN map_pin_id;
ALTER TABLE users DROP COLUMN platform_role;
