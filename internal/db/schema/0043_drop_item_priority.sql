-- 0043_drop_item_priority.sql: items have no priority. Top-level items order newest first, and
-- nothing else read the column. messages.priority (inbox ordering) is unrelated and stays.
ALTER TABLE items DROP COLUMN priority;
