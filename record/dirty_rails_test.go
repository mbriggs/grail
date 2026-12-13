package record_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"grail/arel"
	"grail/record"
)

func TestRailsDirty(t *testing.T) {
	root := os.Getenv("GRAIL_RAILS_ROOT")
	if root == "" {
		t.Skip("set GRAIL_RAILS_ROOT to a Rails checkout")
	}
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activemodel/lib"), "-ractive_model", "-rjson", "-e", `
class Item
  include ActiveModel::Dirty
  define_attribute_methods :stock, :name
  attr_reader :stock, :name
  def initialize
    @stock = 0
    @name = "tea"
  end
  def stock=(x)
    stock_will_change! unless @stock == x
    @stock = x
  end
  def name=(x)
    name_will_change! unless @name == x
    @name = x
  end
end
item = Item.new
item.name = nil
item.stock = 1
item.stock = 3
puts JSON.generate(item.changes)
item.restore_attributes([:name])
puts JSON.generate(item.changes)
item.changes_applied
puts JSON.generate(item.previous_changes)
puts JSON.generate(item.changes)
`)
	want, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(want))
	}
	name := arel.Column[item, string]("name")
	stock := arel.Column[item, int]("stock")
	var got bytes.Buffer
	write := func(d record.Diff[item]) {
		t.Helper()
		row := map[string][2]any{}
		if delta := record.NullableChangeFor(d, name); delta.Changed() {
			row["name"] = [2]any{delta.Before, delta.After}
		}
		if delta := record.ChangeFor(d, stock); delta.Changed() {
			row["stock"] = [2]any{delta.Before, delta.After}
		}
		if err := json.NewEncoder(&got).Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	var patch record.Changes[item]
	original := "tea"
	record.SetNullable(&patch, name, &original, nil)
	record.Set(&patch, stock, 0, 1)
	record.Set(&patch, stock, 0, 3)
	write(patch.Diff())
	patch.Clear(name)
	write(patch.Diff())
	previous := patch.Diff()
	patch.Clear()
	write(previous)
	write(patch.Diff())
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatalf("Rails %sGrail %s", want, got.String())
	}
}
