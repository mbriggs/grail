if vim.g.loaded_grail then
	return
end
vim.g.loaded_grail = true

vim.filetype.add({ extension = { grail = "grail" } })

vim.treesitter.query.add_predicate("grail-html?", function(_, _, source)
	return type(source) == "number" and not vim.api.nvim_buf_get_name(source):match("%.text%.grail$")
end)
