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

func check(db record.DB, client *http.Client, req *http.Request) {
	web.RecordForm[Row, Input]("row")
	web.ChildRecordForm[Row, Input]("row")
	web.RecordForm[Row, Bad]("row")        // want "record-form-tags"
	web.ChildRecordForm[Input, Bad]("row") // want "record-form-tags"
	record.TransactionFunc(nil, db, func(tx record.DB) {
		func() { db.Read() }() // want "transaction-escape"
		client.Do(req)         // want "network-in-transaction"
		record.AfterCommit(tx, func() { db.Read(); client.Do(req) })
		record.AfterRollback(tx, func() { db.Read() })
	})
}
func bad() error               { return model.Errors[Row]{} } // want "zero-validation-error"
func valid() model.Errors[Row] { return model.Errors[Row]{} }

type Page struct{}

func filters() {
	web.BindPages(nil, nil, nil, nil, web.Methods[*Page]{})
	_ = web.Filters[*Page]{
		{Name: "known", Only: []string{"Show"}},
		{Skip: "known", Except: []string{"Show"}},
		{Only: []string{"Delte"}},  // want "filter-references"
		{Except: []string{"Shwo"}}, // want "filter-references"
		{Skip: "missing"},          // want "filter-references"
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
