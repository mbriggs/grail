package inventory

import (
	"context"
	"database/sql"
)

func PhotoPreview(ctx context.Context, db *sql.DB, token string) (string, []byte, error) {
	var key string
	var preview []byte
	err := db.QueryRowContext(ctx, `SELECT blob_key,NULL FROM product_photos WHERE access_token=?1
 UNION ALL SELECT blob_key,preview FROM gallery_photos WHERE access_token=?1`, token).Scan(&key, &preview)
	return key, preview, err
}

func OriginalPhoto(ctx context.Context, db *sql.DB, token string) (ProductPhoto, error) {
	var photo ProductPhoto
	err := db.QueryRowContext(ctx, `SELECT product_id,blob_key,filename FROM product_photos WHERE access_token=?1
 UNION ALL SELECT product_id,blob_key,filename FROM gallery_photos WHERE access_token=?1 AND preview IS NOT NULL`, token).Scan(&photo.ProductID, &photo.BlobKey, &photo.Filename)
	return photo, err
}

func UploadPreview(ctx context.Context, db *sql.DB, key string) ([]byte, error) {
	var data []byte
	err := db.QueryRowContext(ctx, "SELECT preview FROM original_uploads WHERE blob_key=? AND preview IS NOT NULL", key).Scan(&data)
	return data, err
}

func SaveUploadPreview(ctx context.Context, db *sql.DB, blob string, id, version int64, data []byte) error {
	var key string
	return db.QueryRowContext(ctx, `UPDATE original_uploads SET preview=? WHERE blob_key=?
 AND EXISTS(SELECT 1 FROM products WHERE id=? AND lock_version=?) RETURNING blob_key`, data, blob, id, version).Scan(&key)
}
