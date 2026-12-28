-- +goose Up
-- Stable IDs in the epoch's first millisecond (node zero, sequence only).
INSERT INTO users (id, handle, display_name, email) VALUES
    (1, 'jsr_system', 'Jamshedpur Tech', 'system@jsr.invalid')
ON CONFLICT DO NOTHING;

INSERT INTO communities (id, slug, name, description, category, owner_id, invite_code, is_public) VALUES
    (10, 'jamshedpur-tech', 'Jamshedpur Tech', 'Meet developers, share projects and find tech jobs across Jamshedpur.', 'Tech', 1, 'JSRTECH', TRUE),
    (20, 'nit-jsr', 'NIT Jamshedpur Devs', 'A campus community for student developers, alumni and coding clubs.', 'Colleges', 1, 'NITJSR', TRUE),
    (30, 'steel-city', 'Steel City Makers', 'Build things together in the Steel City, from electronics to metalwork.', 'City', 1, 'STEELCITY', TRUE)
ON CONFLICT DO NOTHING;

INSERT INTO memberships (community_id, user_id) VALUES (10, 1), (20, 1), (30, 1)
ON CONFLICT DO NOTHING;

INSERT INTO channels (id, community_id, name, topic, kind, position, last_message_id) VALUES
    (101, 10, 'welcome', 'Start here and introduce yourself to the community.', 0, 0, 1001),
    (102, 10, 'general', 'Ask tech questions and meet other locals.', 0, 1, 0),
    (103, 10, 'announcements', 'Community news, events and meetup dates.', 1, 2, 0),
    (104, 10, 'bistupur', 'Coffee chats and coworking spots in Bistupur.', 0, 3, 0),
    (105, 10, 'sakchi', 'Find study groups and meetups around Sakchi.', 0, 4, 0),
    (106, 10, 'nit-jamshedpur', 'Connect with NIT students and alumni.', 0, 5, 0),
    (107, 10, 'tech-jobs', 'Share openings with location, pay and application details.', 0, 6, 0),
    (108, 10, 'builders-showcase', 'Post a demo and tell us what feedback would help.', 0, 7, 0),
    (201, 20, 'welcome', 'Introduce yourself and find a coding club.', 0, 0, 1002),
    (202, 20, 'general', 'Campus events, coding questions and study groups.', 0, 1, 0),
    (203, 20, 'hackathons', 'Find teammates and share upcoming contests.', 0, 2, 0),
    (301, 30, 'welcome', 'Meet local makers and share your interests.', 0, 0, 1003),
    (302, 30, 'general', 'Ask for advice on parts, tools and repairs.', 0, 1, 0),
    (303, 30, 'workshops', 'Plan hands-on sessions and share workshop dates.', 0, 2, 0)
ON CONFLICT DO NOTHING;

INSERT INTO messages (id, channel_id, author_id, client_nonce, body) VALUES
    (1001, 101, 1, '00000000-0000-4000-8000-000000000001', 'Welcome to Jamshedpur Tech! Say hello in #general, share a demo in #builders-showcase or check #tech-jobs for openings.'),
    (1002, 201, 1, '00000000-0000-4000-8000-000000000002', 'Welcome to NIT Jamshedpur Devs! Tell us what you are learning in #general and find teammates in #hackathons.'),
    (1003, 301, 1, '00000000-0000-4000-8000-000000000003', 'Welcome to Steel City Makers! What are you building? Share your project in #general or host a session in #workshops.')
ON CONFLICT DO NOTHING;

-- +goose Down
DELETE FROM messages WHERE author_id = 1 AND (channel_id, id) IN ((101, 1001), (201, 1002), (301, 1003));
DELETE FROM channels WHERE id IN (101, 102, 103, 104, 105, 106, 107, 108, 201, 202, 203, 301, 302, 303);
DELETE FROM memberships WHERE user_id = 1 AND community_id IN (10, 20, 30);
DELETE FROM communities WHERE id IN (10, 20, 30) AND owner_id = 1;
DELETE FROM users WHERE id = 1 AND handle = 'jsr_system';
