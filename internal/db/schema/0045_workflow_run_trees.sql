-- 0045_workflow_run_trees.sql: every rw tree a run recorded, in repo-name order.
-- sha and review_worktree_id stay the first tree, so a row written before this
-- column (NULL) still works through those two columns alone.
ALTER TABLE workflow_runs ADD COLUMN trees_json TEXT;
