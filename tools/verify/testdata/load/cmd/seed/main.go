// Command seed fills the shop: 10,000 products, 200 people and 50,000 jobs for tomorrow.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"example.org/shop/domain"
	"example.org/shop/domain/product"
	"example.org/shop/internal/boot"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
)

func main() {
	if err := seed(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func seed(ctx context.Context) error {
	pool, err := boot.Database(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	db := boot.Wrap(pool)
	_, err = record.Transaction(ctx, db, func(tx record.Tx) (struct{}, error) {
		for n := range 10_000 {
			row := domain.Products.New()
			row.Name, row.Price, row.Stock, row.Listed = fmt.Sprintf("Product %d", n+1), 1, 1, true
			if _, err := domain.Products.Save(ctx, tx, row); err != nil {
				return struct{}{}, err
			}
		}
		return struct{}{}, nil
	})
	for range 50 {
		_, jobErr := record.Transaction(ctx, db, func(tx record.Tx) (struct{}, error) {
			return struct{}{}, product.Listings.EnqueueAllWith(ctx, tx, make([]product.Listing, 1000), job.Options{At: time.Now().Add(24 * time.Hour)})
		})
		err = errors.Join(err, jobErr)
	}
	for n := range 200 {
		_, userErr := domain.CreateUser(ctx, db, fmt.Sprintf("person%d@example.org", n), "a password for the load test")
		err = errors.Join(err, userErr)
	}
	return err
}
