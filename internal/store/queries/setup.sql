-- name: GetSetupState :one
SELECT checklist_hidden, tested_channel FROM setup_state;

-- name: HideChecklist :execrows
UPDATE setup_state SET checklist_hidden = 1 WHERE checklist_hidden = 0;

-- name: SetTestedChannel :execrows
UPDATE setup_state SET tested_channel = sqlc.arg(channel) WHERE tested_channel <> sqlc.arg(channel);
