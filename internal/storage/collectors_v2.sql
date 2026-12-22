-- Lite and Full require separate explicit approvals. Each mode still has
-- exactly one active and one pending slot per stable node.
DROP INDEX active_node;
DROP INDEX pending_node;
CREATE UNIQUE INDEX active_node ON grants(node, substr(agent,1,3)) WHERE state='active';
CREATE UNIQUE INDEX pending_node ON grants(node, substr(agent,1,3)) WHERE state='pending';
PRAGMA user_version=2;
