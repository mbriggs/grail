package controllers

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

// StockCountController edits the units of many products in one table.
type StockCountController struct{ ApplicationController }

// stockRow is a line of the table. Name and Version have no form tag, so nobody can send them.
type stockRow struct {
	ID      int64
	Name    string
	Version int64
	Shown   int32 `form:"shown" label:"Stock shown"` // What the page said before anyone typed.
	Units   int32 `form:"units" label:"Units"`
}

// counted leaves alone a row that nobody typed in, even if its stock has since changed.
func (r stockRow) counted() bool { return r.Units != r.Shown }

const stockRowLimit = 200

var (
	stockRows      = web.ChildRecordForm[stockRow, stockRow](web.ChildOptions{Name: "products", Limit: stockRowLimit, EditOnly: true})
	stockCountPage = web.Page("stock_count/edit", (*StockCountController).Edit)
)

type stockCount struct {
	Rows []web.ChildRecord[stockRow, stockRow]
}

func (c StockCountController) Actions() web.Actions {
	return web.BindActions(c, web.Methods[*StockCountController]{
		Edit:   stockCountPage.Run,
		Update: (*StockCountController).Update,
	})
}

func (c *StockCountController) Edit(ctx context.Context) (stockCount, error) {
	c.Title = "Count stock"
	rows, err := c.load(ctx, c.DB, countedProducts(), nil)
	return stockCount{rows}, err
}

func countedProducts() record.Collection[inventory.Product] {
	return inventory.Products.Order(inventory.Products.ID.Asc()).Limit(stockRowLimit)
}

func (*StockCountController) load(ctx context.Context, db record.DB, query record.Collection[inventory.Product], r *http.Request) ([]web.ChildRecord[stockRow, stockRow], error) {
	products, err := query.All(ctx, db)
	if err != nil {
		return nil, err
	}
	saved := make([]stockRow, len(products))
	for i, p := range products {
		saved[i] = stockRow{ID: p.ID, Name: p.Name, Version: p.LockVersion, Shown: p.InventoryCount, Units: p.InventoryCount}
	}
	var issues model.Errors[stockRow] // Update reads each row's own.
	return stockRows.Parse("products", saved, r, &issues)
}

// Update saves every row or none. The rows stay locked from the check until the save.
func (c *StockCountController) Update(ctx context.Context) (web.Response, error) {
	refused := false
	rows, err := record.Transaction(ctx, c.DB, func(tx record.Tx) ([]web.ChildRecord[stockRow, stockRow], error) {
		rows, err := c.load(ctx, tx, countedProducts().ForUpdate(), c.Request)
		if errors.Is(err, params.ErrRowConflict) {
			c.Alert, refused = "A product was deleted. Check the rest and save again.", true
		} else if err != nil {
			return nil, err
		}
		for i := range rows {
			row := &rows[i]
			row.Form.AddErrors(checkCount(row.Original.Units, &row.Input))
			refused = refused || !row.Form.OK()
		}
		if refused {
			return rows, nil
		}
		return rows, saveCounts(ctx, tx, rows)
	})
	if err != nil {
		return nil, err
	}
	if refused {
		c.Title = "Count stock"
		return stockCountPage.Render(c, stockCount{rows}, http.StatusUnprocessableEntity), nil
	}
	return c.notices.Redirect(c.Request, string(c.Paths), 0, "Saved the count."), nil
}

func checkCount(stock int32, row *stockRow) (issues model.Errors[stockRow]) {
	units := model.Field[stockRow, int32]("units")
	switch {
	case !row.counted() || row.Units == stock:
	case row.Units < 0:
		issues.Add(units, "Stock cannot be negative.")
	case row.Shown != stock:
		issues.Add(units, fmt.Sprintf("Stock is now %d. Check your count and save again.", stock))
		row.Shown = stock // Saving again confirms the count.
	}
	return issues
}

func saveCounts(ctx context.Context, tx record.Tx, rows []web.ChildRecord[stockRow, stockRow]) error {
	for _, row := range rows {
		if !row.Input.counted() || row.Input.Units == row.Original.Units {
			continue
		}
		if _, err := inventory.PatchProduct(ctx, tx, row.ID, row.Original.Version, func(p inventory.Product) (inventory.Product, error) {
			p.InventoryCount = row.Input.Units
			return p, nil
		}); err != nil {
			return err
		}
	}
	return nil
}
