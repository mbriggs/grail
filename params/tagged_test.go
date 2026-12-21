package params_test

import (
	"encoding/json"
	"mime/multipart"
	"net/url"
	"testing"
	"time"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
)

func TestTaggedForm(t *testing.T) {
	type Identity struct {
		Email string `form:"email"`
	}
	type input struct {
		Date  time.Time             `form:"date"`
		Count *int16                `form:"count"`
		File  *multipart.FileHeader `form:"file"`
		Identity
		Token  string `form:"-"`
		Name   string `form:"name"`
		ID     int64  `path:"id"`
		Price  int64  `form:"price"`
		Limit  int32  `form:"limit"`
		Admin  bool   `db:"admin"`
		Active bool   `form:"active"`
	}
	s := params.Tagged[input]("item").WithCheckboxes().Must()
	old := input{ID: 42, Identity: Identity{"verified"}}
	file := &multipart.FileHeader{Filename: "a.png"}
	form := &multipart.Form{Value: url.Values{
		"item[id]": {"1"}, "item[admin]": {"0", "1"}, "item[email]": {"forged"}, "item[token]": {"x"},
		"item[name]": {"Ada"}, "item[count]": {"2"}, "item[limit]": {"3"}, "item[price]": {"4"},
		"item[active]": {"0", "1"}, "item[date]": {"2026-01-02"},
	}, File: map[string][]*multipart.FileHeader{"item[file]": {file}}}
	got, err := s.ApplyMultipart(old, form)
	if err != nil || got.ID != old.ID || got.Admin || got.Email != old.Email || got.Token != "" {
		t.Fatal("changed protected fields", got, err)
	}
	if got.Name != "Ada" || got.Count == nil || *got.Count != 2 || got.Limit != 3 || got.Price != 4 || !got.Active || got.Date.Day() != 2 || got.File != file {
		t.Fatal(got)
	}
	if !s.Supplied(form.Value, model.Field[input, bool]("active")) {
		t.Fatal("missing checkbox")
	}
	form.File["item[name]"] = []*multipart.FileHeader{file}
	if next, err := s.ApplyMultipart(old, form); err == nil || next != old {
		t.Fatal("file collision", next, err)
	}
	if next, err := s.ApplyJSON(old, map[string]json.RawMessage{"admin": []byte("true"), "email": []byte(`"x"`)}); err == nil || next != old {
		t.Fatal("accepted untagged JSON", next, err)
	}
}

func TestTaggedDefinition(t *testing.T) {
	type duplicate struct {
		Name  string `form:"name"`
		Alias string `form:"name"`
	}
	bad := params.Tagged[duplicate]("item")
	if _, ok := bad.Key(model.Field[duplicate, string]("name")); ok {
		t.Fatal("invalid selection exposed a key")
	}
	for i, err := range []error{
		bad.Err(), params.Tagged[int]("item").Err(),
		params.Tagged[struct{ Name string }]("item").Err(),
		params.Tagged[struct {
			Name string `form:"name"`
		}]("a[b]").Err(),
		params.Tagged[struct {
			Name string `form:""`
		}]("item").Err(),
		params.Tagged[struct {
			Name string `form:"name,omitempty"`
		}]("item").Err(),
		params.Tagged[struct {
			Name string `form:"name[]"`
		}]("item").Err(),
		params.Tagged[struct {
			Name []byte `form:"name"`
		}]("item").Err(),
	} {
		if err == nil {
			t.Errorf("accepted definition %d", i)
		}
	}
}

func BenchmarkFormSelection(b *testing.B) {
	type edit struct {
		Name  string `form:"name" db:"name"`
		Count int64  `form:"count" db:"count"`
	}
	for name, fields := range map[string]params.Selection[edit]{
		"permit": params.Permit(model.Field[edit, string]("name"), model.Field[edit, int64]("count")).Must(),
		"tagged": params.Tagged[edit]("edit").Must(),
	} {
		for _, count := range []string{"42", "42x"} {
			b.Run(name+"/"+count, func(b *testing.B) {
				values := url.Values{"edit[name]": {"Tea"}, "edit[count]": {count}}
				b.ReportAllocs()
				for b.Loop() {
					_, err := fields.Apply(edit{}, values)
					if (err != nil) != (count == "42x") {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func TestTaggedControlValidation(t *testing.T) {
	for name, err := range map[string]error{
		"not text": params.Tagged[struct {
			Count int `form:"count" control:"email"`
		}]("item").Err(),
		"unknown": params.Tagged[struct {
			Title string `form:"title" control:"bogus"`
		}]("item").Err(),
		"bad textarea": params.Tagged[struct {
			Enabled bool `form:"enabled" control:"textarea"`
		}]("item").Err(),
	} {
		if err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}
