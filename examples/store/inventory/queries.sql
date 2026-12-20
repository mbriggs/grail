-- name: listProductSummaries :many
-- params: pattern
-- into: ProductSummary
SELECT p.id, p.name, p.inventory_count, count(s.id) AS subscriber_count
FROM products p LEFT JOIN subscribers s ON s.product_id = p.id
WHERE p.name ILIKE @pattern
GROUP BY p.id
ORDER BY p.name, p.id;
