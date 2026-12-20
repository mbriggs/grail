-- name: GallerySources :each
-- params: keys []string
-- result: access_token string, product_id int64, filename string
WITH wanted AS (SELECT value FROM json_each(:keys))
SELECT access_token, product_id, filename FROM product_photos WHERE access_token IN wanted
UNION ALL
SELECT access_token, product_id, filename FROM gallery_photos WHERE access_token IN wanted;

-- name: PhotoPreview :one
-- params: token string
-- result: blob_key string, preview []byte
SELECT blob_key, NULL AS preview FROM product_photos WHERE access_token = :token
UNION ALL
SELECT blob_key, preview FROM gallery_photos WHERE access_token = :token;

-- name: OriginalPhoto :one
-- params: token string
-- result: product_id int64, blob_key string, filename string
SELECT product_id, blob_key, filename FROM product_photos WHERE access_token = :token
UNION ALL
SELECT product_id, blob_key, filename FROM gallery_photos
WHERE access_token = :token AND preview IS NOT NULL;

-- name: UploadPreview :one
-- params: key string
-- result: preview []byte
SELECT preview FROM original_uploads WHERE blob_key = :key AND preview IS NOT NULL;

-- name: SaveUploadPreview :one
-- params: blob string, id int64, version int64, data []byte
-- result: blob_key string
UPDATE original_uploads SET preview = :data
WHERE blob_key = :blob AND EXISTS (
    SELECT 1 FROM products WHERE id = :id AND lock_version = :version
)
RETURNING blob_key;

-- name: PhotoAttached :one
-- params: key string
-- result: attached bool
SELECT EXISTS(SELECT 1 FROM product_photos WHERE blob_key = :key)
    OR EXISTS(SELECT 1 FROM gallery_photos WHERE blob_key = :key) AS attached;

-- name: OriginalInUse :one
-- params: key string
-- result: in_use bool
SELECT EXISTS(SELECT 1 FROM original_uploads WHERE blob_key = :key)
    OR EXISTS(SELECT 1 FROM product_photos WHERE blob_key = :key)
    OR EXISTS(SELECT 1 FROM gallery_photos WHERE blob_key = :key) AS in_use;
