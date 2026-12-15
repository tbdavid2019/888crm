-- name: get-card-templates
SELECT id, created_at, updated_at, name, description, kind, channel, card, native_payload,
       variables, fallback_text, enabled, approved_for_ai
FROM card_templates
WHERE ($1 = false OR enabled = true)
ORDER BY name;

-- name: get-card-template
SELECT id, created_at, updated_at, name, description, kind, channel, card, native_payload,
       variables, fallback_text, enabled, approved_for_ai
FROM card_templates WHERE id = $1;

-- name: get-card-template-by-name
SELECT id, created_at, updated_at, name, description, kind, channel, card, native_payload,
       variables, fallback_text, enabled, approved_for_ai
FROM card_templates WHERE name = $1;

-- name: insert-card-template
INSERT INTO card_templates (name, description, kind, channel, card, native_payload, variables, fallback_text, enabled, approved_for_ai)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
RETURNING id;

-- name: update-card-template
UPDATE card_templates
SET name = $2, description = $3, kind = $4, channel = $5, card = $6, native_payload = $7,
    variables = $8, fallback_text = $9, enabled = $10, approved_for_ai = $11, updated_at = now()
WHERE id = $1;

-- name: delete-card-template
DELETE FROM card_templates WHERE id = $1;

-- name: insert-card-action
INSERT INTO card_actions (id, conversation_id, template_id, label, action_type, url, payload)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: get-card-action
SELECT id, created_at, conversation_id, template_id, label, action_type, url, payload
FROM card_actions WHERE id = $1;
