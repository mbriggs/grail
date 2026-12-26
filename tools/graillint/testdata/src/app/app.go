package app

import (
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
	"net/http"
	"path/filepath"
)

type Row struct {
	ID   int    `db:"id"`
	Name string `db:"name"`
}
type Input struct {
	Name string `form:"name" label:"Name"`
}
type Bad struct {
	Name int `form:"name" label:"Name"`
}

// Own is a page's row. It is its own record, so it needs no db tags.
type Own struct {
	ID   int32
	Name string `form:"name" label:"Name"`
}
type Drifted struct {
	ID   int
	Name string `db:"title" form:"name" label:"Name"`
}

func check(db record.DB, client *http.Client, req *http.Request) {
	web.RecordForm[Row, Input]("row")
	web.ChildRecordForm[Row, Input]("row")
	web.RecordForm[Row, Bad]("row")        // want "record-form-tags"
	web.ChildRecordForm[Input, Bad]("row") // want "record-form-tags"
	web.RecordForm[Own, Own]("row")
	web.ChildRecordForm[Own, Own]("row")
	web.ChildRecordForm[Drifted, Drifted]("row") // want "record-form-tags"
	web.ChildRecordForm[Input, Input]("row")     // want "record-form-tags"
	record.TransactionFunc(nil, db, func(tx record.DB) {
		func() { db.Read() }() // want "transaction-escape"
		client.Do(req)         // want "network-in-transaction"
		record.AfterCommit(tx, func() { db.Read(); client.Do(req) })
		record.AfterRollback(tx, func() { db.Read() })
		record.Callbacks(tx).AfterCommit(func() { db.Read(); client.Do(req) })
		record.Callbacks(tx).AfterRollback(func() { db.Read() })
		record.AfterAllTransactionsCommit(func() { db.Read(); client.Do(req) }, record.Callbacks(tx))
	})
}
func bad() error               { return model.Errors[Row]{} } // want "zero-validation-error"
func valid() model.Errors[Row] { return model.Errors[Row]{} }

type Page struct{ web.Controller }

func filters() {
	_ = web.Methods[*Page]{Show: nil, Custom: web.Custom[*Page]{"Retry": nil}, Member: web.Custom[*Page]{"POST archive": nil}}
	_ = web.Filters[*Page]{
		{Name: "known", Only: []string{"Show", "Retry", "POST archive"}},
		{Skip: "known", Except: []string{"Show"}},
		{Only: []string{"Delte"}},       // want "filter-references"
		{Only: []string{"POST archve"}}, // want "filter-references"
		{Except: []string{"Shwo"}},      // want "filter-references"
		{Skip: "missing"},               // want "filter-references"
	}
}

func paths(value string) {
	_ = filepath.Clean(value) != value // want "path-separators"
	_ = filepath.Clean(value) != filepath.FromSlash(value)
}

type Draft struct{ revision *Draft }
type opsDraft struct{}

func (opsDraft) Save(ctx, db any, row Draft) {}
func (opsDraft) New() Draft                  { return Draft{} }
func saves(table opsDraft) {
	table.Save(nil, nil, Draft{}) // want "untracked-record-save"
	table.Save(nil, nil, table.New())
}

func (Input) Validate() model.Errors[Row] { return model.Errors[Row]{} }
func validation(in Input, n int) (Row, error) {
	errs := in.Validate()
	switch n {
	case 1:
		return Row{}, errs // want "zero-validation-error"
	case 2:
		return Row{}, in.Validate() // want "zero-validation-error"
	case 3:
		return Row{}, model.Errors[Row]{} // want "zero-validation-error"
	}
	return Row{}, errs.Err()
}

func guarded(errs model.Errors[Row], force bool) error {
	if errs.Len() != 0 {
		return errs
	}
	if force {
		errs.AddBase("required", "required")
		return errs
	}
	return nil
}

type Issues = model.Errors[Row]

func pointer(errs *Issues) error {
	return errs // want "zero-validation-error"
}

func alias(errs Issues) error {
	return errs // want "zero-validation-error"
}

func checked(errs Issues, n int) error {
	if errs.Len() > 0 {
		println(n)
		return errs
	}
	switch n {
	case 1:
		errs.AddBase("bad", "bad")
		return errs
	}
	if errs.Len() != 0 {
		errs = Issues{}
		return errs // want "zero-validation-error"
	}
	return nil
}

type store struct{ DB record.DB }

func read(db record.DB)         {}
func schedule(tx, db record.DB) {}

func methods(db record.DB, s store, client *http.Client, req *http.Request) {
	_ = db.Transaction(nil, func(tx record.DB) error {
		db.Read()      // want "transaction-escape"
		read(db)       // want "transaction-escape"
		client.Do(req) // want "network-in-transaction"
		read(tx)
		schedule(tx, db)
		_ = tx.AfterCommit(func() { db.Read(); client.Do(req) })
		return tx.Transaction(nil, func(inner record.DB) error {
			tx.Read() // want "transaction-escape"
			inner.Read()
			return nil
		})
	})
	_ = s.DB.Transaction(nil, func(tx record.DB) error {
		read(s.DB) // want "transaction-escape"
		return nil
	})
}

func (*Page) Filter() web.Filters[*Page]        { return nil } // want "filter-method"
func (*Page) BeforeFilters() web.Filters[*Page] { return nil } // want "filter-method"
func (*Page) Filters() web.Filters[*Page]       { return nil }

type Renamed struct {
	Title string `form:"name" label:"Name"`
}

type Missing struct {
	Size string `form:"size" label:"Size"`
}

type Upload struct {
	Name http.Header `form:"name" label:"Name"`
}

func mismatches() {
	web.RecordForm[Row, Renamed]("row") // want "the input has Title string but the record has Name string"
	web.RecordForm[Row, Missing]("row") // want `tagged db:"size"`
	web.RecordForm[Row, Upload]("row")  // want "the input has Name http.Header but the record has Name string"
}
