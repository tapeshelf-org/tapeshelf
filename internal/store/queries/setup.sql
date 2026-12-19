-- name: GetSetupState :one
SELECT checklist_hidden, tested_channel, ended_at FROM setup_state;

-- name: EndSetup :execrows
UPDATE setup_state SET ended_at = sqlc.arg(at) WHERE ended_at IS NULL;

-- name: HideChecklist :execrows
UPDATE setup_state SET checklist_hidden = 1 WHERE checklist_hidden = 0;

-- name: SetTestedChannel :execrows
UPDATE setup_state SET tested_channel = sqlc.arg(channel) WHERE tested_channel <> sqlc.arg(channel);
