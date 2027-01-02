-- Run from the repo root: nvim --clean --headless -l integrations/neovim/tests/java_hover_spec.lua
local plugin_root = vim.fs.dirname(vim.fs.dirname(vim.fn.fnamemodify(debug.getinfo(1, 'S').source:sub(2), ':p')))
vim.opt.runtimepath:prepend(plugin_root)
package.path = plugin_root .. '/lua/?.lua;' .. plugin_root .. '/lua/?/init.lua;' .. package.path

local work_dir = vim.fn.resolve(vim.fn.tempname())
vim.env.KOTLIN_LSP_CACHE = work_dir .. '/cache'
local project_dir = work_dir .. '/project'
local package_dir = work_dir .. '/sdk/sources/android-36/android/app'
vim.fn.mkdir(project_dir, 'p')
vim.fn.mkdir(package_dir, 'p')

---@return string uri
local function write(path, lines)
  vim.fn.writefile(lines, path)
  vim.fn.bufload(vim.fn.bufadd(path))
  return vim.uri_from_fname(path)
end

-- The name lookup gives both declarations of `finish`, and the hover only one.
local activity_uri = write(package_dir .. '/Activity.java', {
  'package android.app;',
  'public class Activity {',
  '  public void finish() { }',
  '  public void finish(int code) { }',
  '}',
})
local use_uri = write(package_dir .. '/Use.java', { 'package android.app;', 'class Use { { activity.finish(1); } }' })
local project_java_uri = write(project_dir .. '/Project.java', { 'class Project { { activity.finish(1); } }' })
local kotlin_uri = write(project_dir .. '/A.kt', { 'class A' })
vim.env.FAKE_SOURCE_URI = kotlin_uri
vim.env.FAKE_CLASS_URI = kotlin_uri

local executable = work_dir .. '/kotlin-lsp'
vim.fn.writefile({ '#!/bin/sh', ('exec nvim --clean --headless -l %s/tests/fake_kotlin_lsp.lua'):format(plugin_root) }, executable)
vim.fn.setfperm(executable, 'rwx------')

local plugin = require 'kotlin_lsp_android'
plugin.setup({ executable = executable })

---@param java_hover string? hover of the server in Java files, without it an error
---@return vim.lsp.Client
local function start_client(java_hover)
  vim.env.FAKE_JAVA_HOVER = java_hover
  local client = assert(vim.lsp.get_client_by_id(assert(vim.lsp.start({ name = 'kotlin_lsp', cmd = plugin.cmd, root_dir = project_dir }, { attach = false, reuse_client = function()
    return false
  end }))))
  assert(vim.wait(5000, function()
    return client.initialized
  end), 'the fake kotlin_lsp client did not initialize')
  return client
end

---@return integer[] line numbers of the result
---@return integer hover_count hover requests during the request
local function request_lines(client, method, uri, line_index)
  local function hover_count()
    return assert(client:request_sync('test/hoverCount', {}, 5000)).result
  end
  local count_before = hover_count()
  local params = { textDocument = { uri = uri }, position = { line = line_index, character = 23 } }
  local response = assert(client:request_sync(method, params, 5000), 'no response to ' .. method)
  assert(response.err == nil, ('%s returned an error: %s'):format(method, vim.inspect(response.err)))
  local lines = vim.tbl_map(function(location)
    return location.range.start.line + 1
  end, response.result or {})
  return lines, hover_count() - count_before
end

local function assert_request(client, method, uri, line_index, want_lines, want_hover_count)
  local lines, hover_count = request_lines(client, method, uri, line_index)
  assert(vim.deep_equal(lines, want_lines), ('%s in %s = lines %s, want %s'):format(method, uri, vim.inspect(lines), vim.inspect(want_lines)))
  assert(hover_count == want_hover_count, ('%s in %s sent %d hover requests, want %d'):format(method, uri, hover_count, want_hover_count))
end

local arguments = vim.uri_encode(vim.json.encode({ activity_uri, 1, 13 }), 'rfc2396')
local client = start_client(
  ('From class: [`android.app.Activity`](command:jetbrains.navigateToLocation?%s)\n```java\npublic void finish(\n    int code\n)\n```'):format(arguments)
)
assert_request(client, 'textDocument/definition', use_uri, 1, { 4 }, 1)
assert_request(client, 'textDocument/declaration', use_uri, 1, { 4 }, 1)
assert_request(client, 'textDocument/typeDefinition', use_uri, 1, { 3, 4 }, 0)
assert_request(client, 'textDocument/definition', project_java_uri, 0, {}, 0)
assert_request(client, 'textDocument/definition', kotlin_uri, 0, { 1 }, 0)
client:stop(true)

-- After a hover error, the result is the name lookup.
client = start_client(nil)
assert_request(client, 'textDocument/definition', use_uri, 1, { 3, 4 }, 1)
client:stop(true)

vim.fn.delete(work_dir, 'rf')
print 'java_hover_spec: ok'
