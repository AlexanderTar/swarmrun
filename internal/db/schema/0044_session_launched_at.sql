-- 0044_session_launched_at.sql: when the session's pane was started. A launch can wait
-- minutes on a plugin update after started_at, and the ack timeout counts from here
-- (BUG-287). NULL while the launch is under way, and for every session that started before
-- this migration: those count from started_at.
ALTER TABLE sessions ADD COLUMN launched_at INTEGER;
