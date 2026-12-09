// Package storage implements independent SQLite WAL persistence, schema
// migrations, online backups (VACUUM INTO / Backup API), and batched
// retention cleanup for Server and Manager (PRD Section 8.7).
package storage
