package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

type charge struct {
	Reference *pgtype.UUID   `db:"reference"`
	Total     pgtype.Numeric `db:"total"`
	ID        int64          `db:"id"`
}
type chargeInput struct {
	Reference *pgtype.UUID   `form:"reference" label:"Reference" control:"uuid"`
	Total     pgtype.Numeric `form:"total" label:"Total" control:"decimal"`
}

func (chargeInput) Validate() model.Errors[charge] { return model.Errors[charge]{} }

func TestFormattedRecord(t *testing.T) {
	const reference = "10ac3268-a6ab-4d35-bd42-8bbc09d2e68f"
	const price = "1234567890123456789.00123"
	bind := web.RecordForm[charge, chargeInput]("charge")
	target := web.Paths("/charges").Form(0)
	form, in := bind(target, charge{}, nil)
	if form.Fields[0].Value != "" || form.Fields[1].Value != "" || in.Total.Valid {
		t.Fatal(form, in)
	}
	r := &http.Request{PostForm: url.Values{"charge[reference]": {strings.ToUpper(reference)}, "charge[total]": {price + "0"}}}
	form, in = bind(target, charge{}, r)
	amount, err := in.Total.Value()
	if !form.OK() || in.Reference == nil || in.Reference.String() != reference || err != nil || amount != price {
		t.Fatal(form, in, amount, err)
	}
	row := charge{ID: 1, Total: in.Total, Reference: in.Reference}
	form, edit := bind(target, row, nil)
	if form.Fields[0].Value != reference || form.Fields[1].Value != price || edit.Reference == row.Reference || edit.Total.Int == row.Total.Int {
		t.Fatal(form, edit)
	}
	for _, raw := range [][]string{nil, {"1", "2"}, {"<bad>"}, {"1e2147483647"}, {""}} {
		r.PostForm["charge[total]"] = raw
		form, _ = bind(target, row, r)
		if form.OK() || len(form.Issues) != 1 || form.Issues[0].Field != "total" {
			t.Fatal(form.Issues)
		}
		if len(raw) > 0 && form.Fields[1].Value != raw[0] {
			t.Fatal("lost rejected price")
		}
	}
	r.PostForm.Set("charge[total]", "20")
	r.PostForm.Set("charge[reference]", "invalid")
	form, _ = bind(target, row, r)
	if form.OK() || form.Issues[0].Code != "invalid_uuid" {
		t.Fatal(form)
	}
	r.PostForm.Set("charge[reference]", "")
	form, cleared := bind(target, row, r)
	if !form.OK() || cleared.Reference != nil || row.Reference.String() != reference {
		t.Fatal(form, cleared)
	}
	type approximate struct {
		Rate float64 `form:"rate" control:"decimal" label:"Rate"`
	}
	rateForm, _ := web.TaggedForm[approximate]("quote")(nil, "/quotes", 0, approximate{Rate: 2.5})
	if rateForm.Fields[0].Value != "2.5" {
		t.Fatal(rateForm)
	}
	tagged := web.TaggedForm[chargeInput]("charge")
	form2, _ := tagged(nil, "/charges", 1, in)
	if form2.Fields[0].Value != reference || form2.Fields[1].Value != price {
		t.Fatal(form2)
	}
	if params.Tagged[struct {
		Price pgtype.UUID `form:"price" control:"decimal"`
	}]("charge").Err() == nil {
		t.Fatal("accepted decimal on a UUID")
	}
	children := web.ChildRecordForm[charge, chargeInput](web.ChildOptions{Name: "charges", Limit: 3})
	var issues model.Errors[struct{}]
	r.PostForm = url.Values{"bill[charges][0][id]": {"1"}, "bill[charges][0][total]": {price}}
	rows, err := children.Parse("bill[charges]", []charge{row}, r, &issues)
	if err != nil || issues.Len() != 0 || len(rows) != 1 || rows[0].Changed || rows[0].Input.Reference == row.Reference {
		t.Fatal(rows, issues, err)
	}
	r.PostForm.Set("bill[charges][0][total]", "999.87")
	rows, err = children.Parse("bill[charges]", []charge{row}, r, &issues)
	if err != nil || issues.Len() != 0 || len(rows) != 1 || !rows[0].Changed {
		t.Fatal(rows, issues, err)
	}
}
