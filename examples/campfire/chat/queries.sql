-- name: ReindexPage :many
-- params: after int64, size int
-- result: id int64, body string, filename string
SELECT m.id, m.body, coalesce(f.filename, '') AS filename
FROM messages m LEFT JOIN message_files f ON f.message_id = m.id
WHERE m.id > :after ORDER BY m.id LIMIT :size;
