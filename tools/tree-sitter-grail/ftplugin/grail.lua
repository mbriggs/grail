if vim.b.did_ftplugin then
	return
end

local root = vim.fs.dirname(vim.fs.dirname(debug.getinfo(1, "S").source:sub(2)))
if not vim.uv.fs_stat(root .. "/parser/grail.so") then
	local result = vim.system({ "make", "-C", root }, { text = true }):wait()
	if result.code ~= 0 then
		vim.notify("Grail parser build failed\n" .. result.stderr, vim.log.levels.ERROR)
		return
	end
end

vim.treesitter.start()
vim.b.did_ftplugin = true
vim.b.undo_ftplugin = "lua vim.treesitter.stop()"
