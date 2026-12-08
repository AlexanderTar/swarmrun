-- 0040_session_pane_pid.sql: the process id of the session's tmux pane, recorded the first
-- time a reconcile tick sees the pane. NULL until then (and for every session that ended
-- before this migration). Reconcile resolves a session crashed only once this process is
-- gone, and a restart signals it, so a lost tmux socket cannot hide a live agent (BUG-199).
ALTER TABLE sessions ADD COLUMN pane_pid INTEGER;
