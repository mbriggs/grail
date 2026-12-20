package record_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/signed"
)

// A link shortener stores a nullable, private URL. Parse once at the input
// boundary and compare domain values before encrypting a changed destination.
type destination struct{ Host, Path, Query string }

func parseDestination(raw string) (destination, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.ForceQuery {
		return destination{}, errors.New("invalid destination")
	}
	return destination{strings.ToLower(u.Host), u.EscapedPath(), u.RawQuery}, nil
}

type shortLink struct {
	ID          int64
	Target      *string
	LockVersion int64 `db:"lock_version"`
}

func TestEncryptedAttribute(t *testing.T) {
	t.Run("postgres", func(t *testing.T) {
		db := testdb.Postgres(t)
		if _, err := db.Exec(t.Context(), "CREATE TABLE links(id bigserial PRIMARY KEY,target text,lock_version bigint NOT NULL DEFAULT 0)"); err != nil {
			t.Fatal(err)
		}
		checkEncryptedLink(t, record.DB(db), record.NewStore[shortLink]("", "links", []string{"id"}, []string{"target"}, nil))
	})
	t.Run("sqlite", func(t *testing.T) {
		db := commitDB(t)
		if _, err := db.ExecContext(t.Context(), "CREATE TABLE links(id integer PRIMARY KEY,target text,lock_version integer NOT NULL DEFAULT 0) STRICT"); err != nil {
			t.Fatal(err)
		}
		q := sqlite.From("", "links", []string{"id", "target", "lock_version"}, func(r *shortLink) []any { return []any{&r.ID, &r.Target, &r.LockVersion} })
		checkEncryptedLink(t, sqlite.DB(db), sqlite.NewStore("", "links", []string{"id"}, []string{"target"}, nil, q))
	})
}

type linkEdit struct {
	Target  *destination
	Changed bool
	Version int64
}

func checkEncryptedLink[D any](t *testing.T, db D, base record.StoreFor[shortLink, D]) {
	t.Helper()
	ctx := t.Context()
	links := base.WithLockVersion()
	target := arel.Column[*shortLink, string]("target")
	old, next := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	keys, err := signed.NewEncryptor[destination]("links.target", old)
	if err != nil {
		t.Fatal(err)
	}
	row, err := links.Create(ctx, db, target.SetPtr(nil))
	if err != nil || row.Target != nil {
		t.Fatal(row, err)
	}
	var edits []linkEdit
	var first string
	for i, input := range []string{"https://Example.org/a%2Fb?x=1", "https://example.org/a%2Fb?x=1", "https://example.org/a%2Fb?x=2", "", "https://example.org/a%2Fb?x=1"} {
		before, findErr := links.Find(ctx, db, row.ID)
		if findErr != nil {
			t.Fatal(findErr)
		}
		fields, findErr := before.editTarget(keys, input)
		if findErr != nil {
			t.Fatal(findErr)
		}
		saved, findErr := links.Update(ctx, db, []any{before.ID, before.LockVersion}, fields...)
		if findErr != nil {
			t.Fatal(findErr)
		}
		loaded, findErr := links.Find(ctx, db, row.ID)
		if findErr != nil || loaded.LockVersion != saved.LockVersion {
			t.Fatal(loaded, findErr)
		}
		var value *destination
		if loaded.Target != nil {
			decoded, decryptErr := keys.Decrypt(*loaded.Target)
			if decryptErr != nil || strings.Contains(*loaded.Target, "example.org") {
				t.Fatal(decoded, decryptErr)
			}
			value = &decoded
			if i == 0 {
				first = *loaded.Target
			}
			if i == 1 && first != *loaded.Target {
				t.Fatal("rewrote unchanged ciphertext")
			}
			if i == 4 && first == *loaded.Target {
				t.Fatal("repeated plaintext reused ciphertext")
			}
		}
		edits = append(edits, linkEdit{value, len(fields) > 0, loaded.LockVersion})
	}
	if fields, editTargetErr := row.editTarget(keys, "http://example.org"); editTargetErr == nil || len(fields) != 0 {
		t.Fatal("insecure destination accepted")
	}
	ring, err := signed.NewEncryptor[destination]("links.target", old, next)
	if err != nil {
		t.Fatal(err)
	}
	if _, rotated, decryptWithRotationErr := ring.DecryptWithRotation(first); decryptWithRotationErr != nil || !rotated {
		t.Fatal(rotated, decryptWithRotationErr)
	}
	// A corrupted record must fail before the change can overwrite it.
	replacement := "A"
	if first[0] == 'A' {
		replacement = "B"
	}
	corrupt := replacement + first[1:]
	broken, err := links.Create(ctx, db, target.Set(corrupt))
	if err != nil {
		t.Fatal(err)
	}
	if fields, err := broken.editTarget(ring, ""); !errors.Is(err, signed.ErrInvalid) || len(fields) != 0 {
		t.Fatal(fields, err)
	}
	checkLinkEdits(t, edits)
}

// Empty input explicitly clears the link in this operation.
func (r shortLink) editTarget(keys *signed.Encryptor[destination], input string) (record.Row[shortLink], error) {
	var current *destination
	if r.Target != nil {
		value, err := keys.Decrypt(*r.Target)
		if err != nil {
			return nil, err
		}
		current = &value
	}
	target := arel.Column[*shortLink, string]("target")
	if input == "" {
		if current == nil {
			return nil, nil
		}
		return record.Row[shortLink]{target.SetPtr(nil)}, nil
	}
	next, err := parseDestination(input)
	if err != nil {
		return nil, err
	}
	if current != nil && *current == next {
		return nil, nil
	}
	raw, err := keys.Encrypt(next, time.Time{})
	if err != nil {
		return nil, err
	}
	return record.Row[shortLink]{target.Set(raw)}, nil
}

func checkLinkEdits(t *testing.T, got []linkEdit) {
	t.Helper()
	a := &destination{"example.org", "/a%2Fb", "x=1"}
	b := &destination{"example.org", "/a%2Fb", "x=2"}
	want := []linkEdit{{a, true, 1}, {a, false, 1}, {b, true, 2}, {nil, true, 3}, {a, true, 4}}
	if !reflect.DeepEqual(got, want) {
		data, _ := json.Marshal(got)
		t.Fatalf("unexpected edits %s", data)
	}
}

func TestRailsEncryptedAttribute(t *testing.T) {
	_, out := railsComparison(t, `
require "uri"
ActiveRecord::Encryption.configure(primary_key: "primary", deterministic_key: "deterministic", key_derivation_salt: "salt")
ActiveRecord::Base.connection.execute("CREATE TEMP TABLE links(id bigserial PRIMARY KEY,target text,lock_version bigint NOT NULL DEFAULT 0)")
class Destination < ActiveRecord::Type::Value
  def cast(input)
    return input if input.nil? || input.is_a?(Hash)
    u = URI.parse(input)
    { Host: u.host.downcase, Path: u.path, Query: u.query }
  end
  def serialize(value) = value && JSON.generate(value)
  def deserialize(raw) = raw && JSON.parse(raw, symbolize_names: true)
end
class Link < ActiveRecord::Base
  attribute :target, Destination.new
  encrypts :target
end
link = Link.create!(target: nil)
raise unless link.reload.target.nil?
inputs = ["https://Example.org/a%2Fb?x=1","https://example.org/a%2Fb?x=1","https://example.org/a%2Fb?x=2",nil,"https://example.org/a%2Fb?x=1"]
raw = []
edits = inputs.map do |input|
  link.target = input
  changed = link.target_changed?
  link.save!
  link.reload
  raw << link.target_before_type_cast
  { Target: link.target, Changed: changed, Version: link.lock_version }
end
raise unless raw[0] == raw[1] && raw[0] != raw[4] && raw[3].nil?
raise if raw.compact.any? { |data| data.include?("example.org") }
print JSON.generate(edits)
`)
	var edits []linkEdit
	if err := json.Unmarshal(out, &edits); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	checkLinkEdits(t, edits)
}
