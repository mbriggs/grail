package inventory

import (
	"context"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

type ProductSummary struct {
	Name            string
	ID              int64
	SubscriberCount int64
	InventoryCount  int32
}

// ProductSummaries includes products with no subscribers and treats search as literal text.
func ProductSummaries(ctx context.Context, db record.DB, search string) ([]ProductSummary, error) {
	return listProductSummaries(ctx, db, "%"+arel.EscapeLike(search)+"%")
}
