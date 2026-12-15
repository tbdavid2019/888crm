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
	{
		id: "0002_card_templates",
		ddl: `
CREATE TABLE IF NOT EXISTS card_templates (
	id SERIAL PRIMARY KEY,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL DEFAULT 'generic',
	channel TEXT NOT NULL DEFAULT '',
	card JSONB NOT NULL DEFAULT '{}',
	native_payload JSONB NOT NULL DEFAULT '{}',
	variables JSONB NOT NULL DEFAULT '[]',
	fallback_text TEXT NOT NULL DEFAULT '',
	enabled BOOLEAN NOT NULL DEFAULT true,
	approved_for_ai BOOLEAN NOT NULL DEFAULT false,
	CONSTRAINT constraint_card_templates_on_kind CHECK (kind IN ('generic', 'native')),
	CONSTRAINT constraint_card_templates_on_name CHECK (name ~ '^[a-zA-Z0-9_-]+$' AND length(name) <= 64)
);
CREATE TABLE IF NOT EXISTS card_actions (
	id TEXT PRIMARY KEY,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	conversation_id BIGINT NULL REFERENCES conversations(id) ON DELETE CASCADE,
	template_id INTEGER NULL REFERENCES card_templates(id) ON DELETE SET NULL,
	label TEXT NOT NULL DEFAULT '',
	action_type TEXT NOT NULL DEFAULT 'postback',
	url TEXT NOT NULL DEFAULT '',
	payload TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS index_card_actions_on_conversation_id ON card_actions(conversation_id);
ALTER TABLE ai_assistants ADD COLUMN IF NOT EXISTS send_card_enabled BOOLEAN NOT NULL DEFAULT false;`,
	},
	{
		id: "0003_telegram_channel",
		// Enum value only; inbox config/identity/message storage reuse
		// existing tables. IF NOT EXISTS keeps it idempotent against
		// schema.sql fresh installs (which dual-write the value).
		ddl: `ALTER TYPE channels ADD VALUE IF NOT EXISTS 'telegram'`,
	},
	{
		id: "0004_messenger_channel",
		// Enum value only; inbox config/identity/message storage reuse
		// existing tables. IF NOT EXISTS keeps it idempotent against
		// schema.sql fresh installs (which dual-write the value).
		ddl: `ALTER TYPE channels ADD VALUE IF NOT EXISTS 'messenger'`,
	},
	{
		id: "0005_line_channel",
		// Enum value + reply-token store + send usage ledger.
		// Reply tokens are server-side only (never in message meta),
		// claimed atomically and cleared on claim. Usage rows record
		// reply (free) vs push (quota) per sender kind for plan/cost
		// decisions and AI timeout rate.
		ddl: `
ALTER TYPE channels ADD VALUE IF NOT EXISTS 'line';
CREATE TABLE IF NOT EXISTS line_reply_tokens (
	id BIGSERIAL PRIMARY KEY,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	inbox_id INTEGER NOT NULL REFERENCES inboxes(id) ON DELETE CASCADE,
	user_id TEXT NOT NULL,
	reply_token TEXT NOT NULL DEFAULT '',
	expires_at TIMESTAMPTZ NOT NULL,
	claimed_at TIMESTAMPTZ NULL,
	CONSTRAINT constraint_line_reply_tokens_unique_user UNIQUE (inbox_id, user_id)
);
CREATE TABLE IF NOT EXISTS line_send_usage (
	id BIGSERIAL PRIMARY KEY,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	inbox_id INTEGER NOT NULL REFERENCES inboxes(id) ON DELETE CASCADE,
	user_id TEXT NOT NULL,
	kind TEXT NOT NULL DEFAULT 'human',
	path TEXT NOT NULL,
	objects INTEGER NOT NULL DEFAULT 1,
	message_uuid UUID NULL
);
CREATE INDEX IF NOT EXISTS index_line_send_usage_on_inbox_created
	ON line_send_usage(inbox_id, created_at);`,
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
