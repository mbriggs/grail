package testlog

import (
	"slices"
	"testing"
	"testing/fstest"
)

func TestReferenceDiscovery(t *testing.T) {
	tree := fstest.MapFS{
		"demo/live_test.go": {Data: []byte(`package demo
 // grail:cross runs this test on every engine.
 func TestLive(t *testing.T){
   helper(t)
   t.Run("nested",func(t *testing.T){ testcases.Reference(t,"GRAIL_PLAYWRIGHT") })
 }
 func TestLocal(t *testing.T){}
 `)},
		"demo/helper_test.go": {Data: []byte(`package demo
 func helper(t *testing.T){
  testcases.RailsFixture(t,nil,nil)
  testcases.Reference(t,"GRAIL_RAILS_ROOT")
  helper(t)
 }
 `)},
		"demo/testdata/bad_test.go": {Data: []byte("invalid")},
	}
	entries, err := discover(tree)
	entry := entries["demo.TestLive"]
	if err != nil || len(entries) != 1 || !entry.cross || !slices.Equal(entry.uses, []string{"GRAIL_PLAYWRIGHT", "GRAIL_RAILS_ROOT"}) {
		t.Fatal(entries, err)
	}
	tree["demo/bad_test.go"] = &fstest.MapFile{Data: []byte("invalid")}
	if _, err := discover(tree); err == nil {
		t.Fatal("ignored invalid test source")
	}
}
