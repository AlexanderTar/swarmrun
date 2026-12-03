-- 0039_item_created_by_assistant.sql: the assistant grant that created an item, kept with the
-- client's name as it was then, so the board can show "by Claude" after the grant is gone.
-- Both are NULL for every item a person or an agent made (docs: SPIKE-101 assistant MCP, Audit).
ALTER TABLE items ADD COLUMN created_by_grant_id TEXT;
ALTER TABLE items ADD COLUMN created_by_client   TEXT;
