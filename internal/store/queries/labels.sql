-- name: ListLabelLayouts :many
SELECT * FROM label_layouts;

-- name: SetLabelLayout :exec
INSERT OR REPLACE INTO label_layouts
    (kind, width, height, columns, rows, top, "left", gap_x, gap_y, shift_x, shift_y, barcode, next_free, version)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);
