-- name: ListProductSummaries :many
-- params: pattern
-- result: id int64, name string, inventory_count int32, subscriber_count int64
SELECT p.id, p.name, p.inventory_count, count(s.id) AS subscriber_count
FROM products p LEFT JOIN subscribers s ON s.product_id = p.id
WHERE p.name ILIKE $1
GROUP BY p.id
ORDER BY p.name, p.id;
