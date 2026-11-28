-- 0037_item_proof.sql: the task-level proof (test, render or check) of a task without units, with its
-- reason. NULL means a legacy task, which behaves as test. Spec 2026-11-28 "Proof types".
ALTER TABLE items ADD COLUMN proof        TEXT;
ALTER TABLE items ADD COLUMN proof_reason TEXT;
