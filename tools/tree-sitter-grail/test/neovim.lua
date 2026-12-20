vim.opt.runtimepath:prepend(vim.fn.getcwd())
vim.cmd("runtime plugin/grail.lua")
vim.cmd("filetype plugin on")

local function open(name, lines)
	vim.cmd("enew!")
	vim.api.nvim_buf_set_lines(0, 0, -1, false, lines)
	vim.cmd("file " .. name)
	vim.cmd("filetype detect")
	assert(vim.bo.filetype == "grail")
	assert(vim.treesitter.highlighter.active[vim.api.nvim_get_current_buf()])
	local parser = vim.treesitter.get_parser()
	local root = parser:parse(true)[1]:root()
	assert(not root:has_error(), root:sexpr())
	return parser, root
end

local parser, root = open("example.html.grail", {
	"{% if data.Visible %}",
	'<a href="{{view.URL(data)}}">{{data.Name}}</a>',
	"{% end %}",
})
local html = assert(parser:children().html, "install the HTML parser to test injections")
assert(not html:trees()[1]:root():has_error())
local captures = vim.treesitter.get_captures_at_pos(0, 1, 16)
assert(
	vim.iter(captures):any(function(c)
		return c.lang == "grail" and c.capture == "function.method.call" and c.metadata.priority == "112"
	end),
	vim.inspect(captures)
)

local folds = vim.treesitter.query.get("grail", "folds")
local _, node = folds:iter_captures(root, 0)()
assert(node:type() == "if_block")

local plain = open("example.text.grail", { "Hi {{data.Name}}!" })
assert(not plain:children().html)
open("example.grail", { "{{data}}" })
