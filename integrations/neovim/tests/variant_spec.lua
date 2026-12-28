-- Run from the repo root: nvim --clean --headless -l integrations/neovim/tests/variant_spec.lua
local plugin_root = vim.fs.dirname(vim.fs.dirname(vim.fn.fnamemodify(debug.getinfo(1, 'S').source:sub(2), ':p')))
vim.opt.runtimepath:prepend(plugin_root)
package.path = plugin_root .. '/lua/?.lua;' .. plugin_root .. '/lua/?/init.lua;' .. package.path

local work_dir = vim.fn.tempname()
local bin_dir = work_dir .. '/bin'
local project_dir = work_dir .. '/project'
vim.fn.mkdir(bin_dir, 'p')
vim.fn.mkdir(project_dir, 'p')

-- A fake proxy and server: it answers `initialize` and `shutdown`, and ignores all other messages.
-- It reads with the event loop, so that SIGUSR1 ends it with exit code 3, like the proxy after the
-- server stops. Neovim itself handles SIGTERM, and permits no `os.exit` in a callback of the event
-- loop.
vim.fn.writefile(vim.split([[
local exit_code

local function send(id, result)
  local body = vim.json.encode({ jsonrpc = '2.0', id = id, result = result })
  io.write(('Content-Length: %d\r\n\r\n%s'):format(#body, body))
  io.flush()
end

local function handle(message)
  if message.method == 'initialize' then
    send(message.id, { capabilities = vim.empty_dict() })
  elseif message.method == 'shutdown' then
    send(message.id, vim.NIL)
  elseif message.method == 'exit' then
    exit_code = 0
  end
end

local received = ''
local stdin = assert(vim.uv.new_pipe())
stdin:open(0)
stdin:read_start(function(_, chunk)
  if not chunk then
    exit_code = 0
    return
  end
  received = received .. chunk
  while true do
    local header_end = received:find('\r\n\r\n', 1, true)
    if not header_end then
      return
    end
    local body_start = header_end + 4
    local body_end = body_start + tonumber(received:match('Content%-Length: (%d+)')) - 1
    if #received < body_end then
      return
    end
    handle(vim.json.decode(received:sub(body_start, body_end)))
    received = received:sub(body_end + 1)
  end
end)
assert(vim.uv.new_signal()):start('sigusr1', function()
  exit_code = 3
end)
while not exit_code do
  vim.wait(60000, function()
    return exit_code ~= nil
  end)
end
os.exit(exit_code)
]], '\n'), bin_dir .. '/server.lua')

-- A fake `kotlin-lsp`. `variant set` fails for the variant `broken`.
vim.fn.writefile(vim.split(([[
#!/bin/sh
dir='%s'
case "$1" in
--stdio)
  echo $$ >> "$dir/servers"
  exec nvim --clean -l "$dir/server.lua"
  ;;
variant)
  echo "$3" > "$dir/variant"
  if [ "$3" = broken ]; then
    echo 'the import failed' >&2
    exit 1
  fi
  ;;
esac
]]):format(bin_dir), '\n'), bin_dir .. '/kotlin-lsp')
vim.fn.setfperm(bin_dir .. '/kotlin-lsp', 'rwxr-xr-x')

vim.fn.writefile({}, project_dir .. '/settings.gradle.kts')
vim.fn.writefile({ 'class A' }, project_dir .. '/A.kt')

local plugin = require('kotlin_lsp_android')
-- The fake is not on PATH, so the test fails if `cmd` or `:AndroidVariant` ignores the option.
plugin.setup({ executable = bin_dir .. '/kotlin-lsp' })
vim.lsp.config('kotlin_lsp', { cmd = plugin.cmd, root_dir = plugin.root_dir, filetypes = { 'kotlin' } })
vim.lsp.enable('kotlin_lsp')

---@return vim.lsp.Client?
local function client_of_buffer()
  return vim.lsp.get_clients({ name = 'kotlin_lsp', bufnr = 0 })[1]
end

vim.cmd.edit(vim.fn.fnameescape(project_dir .. '/A.kt'))
assert(vim.wait(10000, function()
  local client = client_of_buffer()
  return client ~= nil and client.initialized
end), 'no kotlin_lsp client attached to A.kt')
local client_id = assert(client_of_buffer()).id

---@type { message: string, level: integer? }[]
local messages = {}
local notify = vim.notify
vim.notify = function(message, level)
  table.insert(messages, { message = message, level = level })
  return notify(message, level)
end

vim.cmd.AndroidVariant 'prodDebug'
assert(#messages == 0, 'a message before the end of the change: ' .. vim.inspect(messages))
assert(vim.wait(10000, function()
  return #messages > 0
end), 'no message at the end of the change')
assert(messages[1].message:find('prodDebug', 1, true) and messages[1].level == nil, vim.inspect(messages))
local variant = vim.fn.readfile(bin_dir .. '/variant')[1]
assert(variant == 'prodDebug', ('variant = %q, want "prodDebug"'):format(variant))
assert(assert(client_of_buffer()).id == client_id, 'the client started again after the change')

vim.cmd.AndroidVariant 'broken'
assert(vim.wait(10000, function()
  return #messages > 1
end), 'no message after a failed change')
assert(messages[2].message == 'the import failed' and messages[2].level == vim.log.levels.ERROR, vim.inspect(messages))

local function crash_server()
  local result = vim.system({ 'sh', '-c', 'kill -USR1 $(cat servers) && : > servers' }, { cwd = bin_dir, text = true }):wait()
  assert(result.code == 0, 'kill failed: ' .. result.stderr)
end

-- A server that crashes again and again gets 3 restarts in a time window.
for _ = 1, 3 do
  local crashed_client = assert(client_of_buffer())
  crash_server()
  assert(vim.wait(10000, function()
    local client = client_of_buffer()
    return client ~= nil and client.id ~= crashed_client.id and client.initialized
  end), 'no restart after a crash')
end
crash_server()
assert(vim.wait(5000, function()
  return #vim.lsp.get_clients({ name = 'kotlin_lsp' }) == 0
end), 'the client runs after the crash')
vim.wait(1000)
assert(#vim.lsp.get_clients({ name = 'kotlin_lsp' }) == 0, 'a fourth restart in the time window')
assert(vim.iter(messages):any(function(entry)
  return entry.level == vim.log.levels.WARN and entry.message:find('exit code 3', 1, true) ~= nil
end), ('messages = %s, want a warning about exit code 3'):format(vim.inspect(messages)))

for _, client in ipairs(vim.lsp.get_clients()) do
  client:stop(true)
end
assert(vim.wait(5000, function()
  return #vim.lsp.get_clients() == 0
end), 'a client started again after a stop with exit code 0')
vim.fn.delete(work_dir, 'rf')
print 'variant_spec: ok'
