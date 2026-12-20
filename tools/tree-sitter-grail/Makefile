parser/grail.so: grammar.js tree-sitter.json
	tree-sitter generate
	mkdir -p parser
	tree-sitter build -o $@

.PHONY: test
test: parser/grail.so
	tree-sitter test
	tree-sitter parse --quiet --stat '../../examples/**/*.grail'
	nvim --headless -u NONE -i NONE -n -l test/neovim.lua
