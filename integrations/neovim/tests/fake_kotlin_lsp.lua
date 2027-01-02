-- A kotlin-lsp stand-in on stdio for specs. `FAKE_CLASS_URI` and `FAKE_SOURCE_URI` are the
-- definition results during and after the indexing. The indexing starts at `initialized` and at
-- `test/beginIndexing`, and ends at `test/endIndexing`. After `test/classOnly`, each result is the
-- class file. `textDocument/references` gives the location `FAKE_REFERENCE_URI`. `workspace/symbol`
-- gives the locations `FAKE_SOURCE_URI` and `FAKE_REFERENCE_URI` for the query, and one more name. In a Gradle script, a definition gives an
-- error, and a hover has empty contents. A hover in `error.gradle.kts` gives an error. In a Java file, a
-- definition is empty, and a hover gives `FAKE_JAVA_HOVER`, or an error without it.
local indexing = false
local class_only = false
local definition_count = 0
local hover_count = 0

local function send(message)
  message.jsonrpc = '2.0'
  local body = vim.json.encode(message)
  io.stdout:write(('Content-Length: %d\r\n\r\n%s'):format(#body, body))
  io.stdout:flush()
end

local function progress(kind)
  send({ method = '$/progress', params = { token = 'indexing', value = { kind = kind, title = 'Indexing' } } })
end

local function location(uri)
  local position = { line = 0, character = 0 }
  return { uri = uri, range = { start = position, ['end'] = position } }
end

local handlers = {
  initialize = function()
    return { capabilities = { definitionProvider = true, hoverProvider = true, referencesProvider = true } }
  end,
  initialized = function()
    indexing = true
    progress 'begin'
  end,
  ['test/beginIndexing'] = function()
    indexing = true
    progress 'begin'
  end,
  ['test/classOnly'] = function()
    class_only = true
  end,
  ['test/endIndexing'] = function()
    indexing = false
    progress 'end'
  end,
  ['test/definitionCount'] = function()
    return definition_count
  end,
  ['test/hoverCount'] = function()
    return hover_count
  end,
  ['textDocument/definition'] = function(params)
    if params.textDocument.uri:match('%.java$') then
      return {}
    end
    if params.textDocument.uri:match('%.gradle%.kts$') then
      return nil, { code = -32603, message = 'no analysis of Gradle scripts' }
    end
    definition_count = definition_count + 1
    return { location((indexing or class_only) and vim.env.FAKE_CLASS_URI or vim.env.FAKE_SOURCE_URI) }
  end,
  ['textDocument/hover'] = function(params)
    hover_count = hover_count + 1
    if params.textDocument.uri:match('%.java$') then
      if not vim.env.FAKE_JAVA_HOVER then
        return nil, { code = -32603, message = 'no hover' }
      end
      return { contents = { kind = 'markdown', value = vim.env.FAKE_JAVA_HOVER } }
    end
    if params.textDocument.uri:match('/error%.gradle%.kts$') then
      return nil, { code = -32603, message = 'no analysis of Gradle scripts' }
    end
    if params.textDocument.uri:match('%.gradle%.kts$') then
      return { contents = { kind = 'markdown', value = '' } }
    end
    return nil
  end,
  ['textDocument/references'] = function()
    return { location(vim.env.FAKE_REFERENCE_URI) }
  end,
  ['workspace/symbol'] = function(params)
    return {
      { name = params.query, location = location(vim.env.FAKE_SOURCE_URI) },
      { name = params.query .. 'Other', location = location(vim.env.FAKE_SOURCE_URI) },
      { name = params.query, location = location(vim.env.FAKE_REFERENCE_URI) },
    }
  end,
  ['workspace/executeCommand'] = function()
    return { code = 'class C', language = 'kotlin' }
  end,
  exit = function()
    os.exit(0)
  end,
}

while true do
  local length
  for line in io.stdin:lines() do
    if line == '\r' or line == '' then
      break
    end
    length = tonumber(line:match '^Content%-Length: (%d+)') or length
  end
  if not length then
    os.exit(0)
  end
  local message = vim.json.decode(io.stdin:read(length))
  local handler = handlers[message.method]
  local result, err
  if handler then
    result, err = handler(message.params)
  end
  if message.id then
    send(err and { id = message.id, error = err } or { id = message.id, result = result == nil and vim.NIL or result })
  end
end
