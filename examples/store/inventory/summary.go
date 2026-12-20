package inventory

import (
	"context"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

type ProductSummary = ListProductSummariesRow

// ProductSummaries includes products with no subscribers and treats search as literal text.
func ProductSummaries(ctx context.Context, db record.DB, search string) ([]ProductSummary, error) {
	return ListProductSummaries(ctx, db, "%"+arel.EscapeLike(search)+"%")
}
