// Package crm888 holds 888crm fork-only infrastructure that must stay
// independent from upstream LibreDesk mechanisms.
//
// Migrations deliberately do NOT use upstream's semver migList
// (cmd/upgrade.go): that list is compared monotonically, so a fork version
// entry would make later upstream migrations be silently skipped. Instead
// the fork keeps its own "888crm_migrations" ledger table and applies
// idempotent DDL on every normal startup. Fresh installs additionally get
// the same DDL dual-written into schema.sql; the runner then simply records
// the ids as applied.
package crm888

import (
	"fmt"

	"github.com/jmoiron/sqlx"
	"github.com/zerodha/logf"
)

// migration is one fork migration. DDL must be idempotent
// (CREATE TABLE IF NOT EXISTS, ADD COLUMN IF NOT EXISTS, ...) because it may
// run against a database where schema.sql already created the objects.
type migration struct {
	id  string
	ddl string
}

// migrations is append-only. Never rename or remove an applied id; add a new
// entry instead.
var migrations = []migration{
	{
		id: "0001_ai_assistant_inboxes",
		ddl: `
CREATE TABLE IF NOT EXISTS ai_assistant_inboxes (
	id SERIAL PRIMARY KEY,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	assistant_id INTEGER NOT NULL REFERENCES ai_assistants(id) ON DELETE CASCADE,
	inbox_id INTEGER NOT NULL REFERENCES inboxes(id) ON DELETE CASCADE,
	enabled BOOLEAN NOT NULL DEFAULT true,
	auto_assign BOOLEAN NOT NULL DEFAULT false,
	CONSTRAINT constraint_ai_assistant_inboxes_unique_inbox UNIQUE (inbox_id)
);
CREATE INDEX IF NOT EXISTS index_ai_assistant_inboxes_on_assistant_id
	ON ai_assistant_inboxes(assistant_id);`,
	},
}

// RunMigrations applies any pending fork migrations. It is safe to call on
// every startup and from concurrent instances: an advisory lock serialises
// runners and every statement is idempotent.
func RunMigrations(db *sqlx.DB, lo *logf.Logger) error {
	tx, err := db.Beginx()
	if err != nil {
		return fmt.Errorf("888crm migrations: begin: %w", err)
	}
	defer tx.Rollback()

	// Serialise concurrent starters; released on commit/rollback.
	if _, err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext('888crm_migrations'))`); err != nil {
		return fmt.Errorf("888crm migrations: lock: %w", err)
	}
	if _, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS "888crm_migrations" (
			id TEXT PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`); err != nil {
		return fmt.Errorf("888crm migrations: create ledger: %w", err)
	}

	applied := map[string]bool{}
	var ids []string
	if err := tx.Select(&ids, `SELECT id FROM "888crm_migrations"`); err != nil {
		return fmt.Errorf("888crm migrations: read ledger: %w", err)
	}
	for _, id := range ids {
		applied[id] = true
	}

	for _, m := range migrations {
		if applied[m.id] {
			continue
		}
		if _, err := tx.Exec(m.ddl); err != nil {
			return fmt.Errorf("888crm migration %s: %w", m.id, err)
		}
		if _, err := tx.Exec(`INSERT INTO "888crm_migrations" (id) VALUES ($1)`, m.id); err != nil {
			return fmt.Errorf("888crm migration %s: record: %w", m.id, err)
		}
		if lo != nil {
			lo.Info("applied 888crm migration", "id", m.id)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("888crm migrations: commit: %w", err)
	}
	return nil
}
