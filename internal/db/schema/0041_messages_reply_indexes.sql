-- Reply lookups (notifyUnansweredQuestions, EnforceCapacity, the budget and
-- print scans) search messages by reply_to or correlation_id for every old
-- acked question. With no index each lookup scanned the whole table, so every
-- reconcile tick cost questions x messages (BUG-195). Partial: most messages
-- have neither column set.
CREATE INDEX messages_reply_to ON messages(reply_to) WHERE reply_to IS NOT NULL;
CREATE INDEX messages_correlation ON messages(correlation_id) WHERE correlation_id IS NOT NULL;
