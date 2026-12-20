# Tree-sitter for Grail

This directory is both a Tree-sitter grammar and a Neovim runtime plugin.
It recognizes Grail output expressions, conditions, loops, partials, yield,
and helper blocks with parameters. The view compiler remains responsible
for type checking, binding names, and validating comparisons.

## Neovim

Add the directory to your runtime path in `init.lua` before plugins load.
Adjust the checkout path as needed.

```lua
vim.opt.runtimepath:prepend(vim.fn.expand("~/src/grail/tools/tree-sitter-grail"))
```

On first opening a `.grail` file, the plugin runs `make` if the parser is
missing. This requires the Tree-sitter CLI, Node.js, Make, and a C compiler.
The generated files stay in this directory. Run `make` after updating the
grammar and restart Neovim to load the new parser.

The plugin starts Tree-sitter highlighting and provides fold queries for
Neovim's `vim.treesitter.foldexpr()`. Install the HTML parser and its highlight
queries for embedded markup. The plugin treats `.text.grail` as plain text
and combines the literal regions of other templates into one HTML document.

## Verification

Run `make test` here to check the grammar corpus, parse the example
templates, and exercise the plugin in headless Neovim with the HTML parser
installed. Run `tree-sitter parse path/to/file.grail` to inspect a syntax tree.
