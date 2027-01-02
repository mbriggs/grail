package main

import (
	"regexp"
	"strings"
	"testing"
)

// Each command and step in a new application's AGENTS.md has to work as written.
func TestAgentsFile(t *testing.T) {
	t.Parallel()
	shop := newGeneratedShop(t)
	text := shop.read("AGENTS.md")
	var blocks []string
	for _, block := range regexp.MustCompile("(?s)```sh\n(.*?)```").FindAllStringSubmatch(text, -1) {
		blocks = append(blocks, block[1])
	}
	if len(blocks) != 3 {
		t.Fatal(len(blocks), "blocks of commands")
	}
	everyday, resources, source := blocks[0], blocks[1], blocks[2]
	const server = "bin/grail server "
	if !strings.Contains(everyday, server) {
		t.Fatal("no server", everyday)
	}
	// The server would wait for a browser. Other tests start it.
	everyday = regexp.MustCompile("(?m)^"+server+".*$").ReplaceAllString(everyday, "")
	shop.run("sh", "-ec", everyday)
	shop.run("sh", "-ec", resources)

	for _, step := range []string{"bin/grail generate scaffold --in billing Invoice number:string", "bin/grail generate migration AddStockToProducts stock:integer", "bin/grail db:migrate", "bin/grail help"} {
		if !strings.Contains(text, "`"+step+"`") {
			t.Fatal("no step", step)
		}
		shop.run("sh", "-ec", step)
	}
	if input := shop.read("billing/invoice/input.go"); !strings.Contains(input, "billing.Invoices.Save(") {
		t.Fatal(input)
	}
	edit := func(path, from, to string) {
		t.Helper()
		before := shop.read(path)
		if strings.Count(before, from) != 1 {
			t.Fatalf("%s has no %q:\n%s", path, from, before)
		}
		shop.write(path, strings.Replace(before, from, to, 1))
	}
	const input = "domain/product/input.go"
	if !strings.Contains(shop.read(input), ") Validate()") {
		t.Fatal(input, "has no Validate")
	}
	edit(input, "Input struct {\n", "Input struct {\n\tStock *int64 `form:\"stock\" label:\"Stock\"`\n")
	edit(input, "row.Price = in.Price\n", "row.Price = in.Price\n\trow.Stock = in.Stock\n")
	edit("web/products_test.go", "editPage := client.Get(path+\"/edit\", 200)", "editPage := client.Get(path+\"/edit\", 200)\n\twebtest.AssertText(t, editPage, \"Stock\")")
	shop.run("sh", "-ec", everyday)
	if out := shop.run("sh", "-ec", source); !strings.HasPrefix(out, "/") {
		t.Error("no folder", out)
	}

	rendered, err := resource{Module: "example.org/shop"}.render("agents.md")
	if err != nil || !strings.Contains(string(rendered), "on PostgreSQL") || !strings.Contains(string(rendered), "GRAIL_APP_TEST_URL") || strings.Contains(text, "GRAIL_APP_TEST_URL") {
		t.Error("the databases' instructions", err)
	}
}
