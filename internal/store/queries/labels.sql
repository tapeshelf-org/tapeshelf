-- name: ListLabelLayouts :many
SELECT * FROM label_layouts;

-- name: SetLabelLayout :exec
INSERT OR REPLACE INTO label_layouts
    (kind, width, height, columns, rows, top, "left", gap_x, gap_y, shift_x, shift_y, barcode, next_free, spine, spine_up, version)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetCaseForm :one
SELECT kind FROM case_form;

-- name: SetCaseForm :exec
INSERT INTO case_form (id, kind) VALUES (1, ?) ON CONFLICT (id) DO UPDATE SET kind = excluded.kind;
