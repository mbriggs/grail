package inventory

import (
	"context"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

type ProductSummary struct {
	ID              int64
	Name            string
	InventoryCount  int32
	SubscriberCount int64
}

// ProductSummaries includes products with no subscribers and treats search as literal text.
func ProductSummaries(ctx context.Context, db record.DB, search string) ([]ProductSummary, error) {
	return listProductSummaries(ctx, db, "%"+arel.EscapeLike(search)+"%")
}
