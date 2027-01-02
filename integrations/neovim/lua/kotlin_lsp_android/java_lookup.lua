-- Definition in the Java files of libraries and of the Android SDK, for which the server returns an
-- empty definition. The hover of the server gives the class or the package of a name, and a text
-- search finds the declaration there. Without a hover, the search goes through the enclosing scopes.
local M = {}

local sources = require 'kotlin_lsp_android.sources'

local type_keywords = { 'class', 'interface', 'enum', 'record', 'object' }

-- Words that can be before a name in an expression, where a declaration has a type.
local expression_keywords = {
  ['assert'] = true,
  ['case'] = true,
  ['do'] = true,
  ['else'] = true,
  ['instanceof'] = true,
  ['new'] = true,
  ['return'] = true,
  ['throw'] = true,
  ['yield'] = true,
}

---@param name string
---@return string Lua pattern
local function word_pattern(name)
  return '%f[%w_]' .. name .. '%f[^%w_]'
end

-- Code text

---@param text string
---@param first integer
---@return integer? last position of the comment or literal that starts at `first`
local function find_end_of_ignored(text, first)
  if text:find('^/%*', first) then
    return select(2, text:find('*/', first + 2, true)) or #text
  end
  if text:find('^//', first) then
    return (text:find('\n', first, true) or #text + 1) - 1
  end
  if text:find('^"""', first) then
    return select(2, text:find('"""', first + 3, true)) or #text
  end
  local quote = text:match('^["\']', first)
  local last = quote and text:find('[\\\n' .. quote .. ']', first + 1)
  while last and text:sub(last, last) == '\\' do
    last = text:find('[\\\n' .. quote .. ']', last + 2)
  end
  return last
end

-- Each position stays the same. The quotes stay, so that a literal still counts as an argument.
---@param text string
---@return string text with spaces in place of comments and the content of literals
local function blank_ignored(text)
  local parts = {}
  local position = 1
  local first = text:find('["\'/]')
  while first do
    local last = find_end_of_ignored(text, first)
    if last then
      local is_comment = text:sub(first, first) == '/'
      local blank_first = is_comment and first or first + 1
      local blank_last = is_comment and last or last - 1
      table.insert(parts, text:sub(position, blank_first - 1))
      table.insert(parts, (text:sub(blank_first, blank_last):gsub('[^\n]', ' ')))
      position = blank_last + 1
    end
    first = text:find('["\'/]', (last or first) + 1)
  end
  table.insert(parts, text:sub(position))
  return table.concat(parts)
end

---@param path string
---@return string? code of a source file, without comments and literals
local function read_code(path)
  local file = io.open(path, 'rb')
  if not file then
    return nil
  end
  local text = file:read('*a')
  file:close()
  return blank_ignored(text)
end

---@param line_index integer
---@param character integer
---@return integer
local function to_offset(code, line_index, character)
  local line_start = 1
  for _ = 1, line_index do
    line_start = (code:find('\n', line_start, true) or #code) + 1
  end
  return line_start + character
end

---@param offset integer
---@return lsp.Location
local function location_at(uri, code, offset)
  local before = code:sub(1, offset - 1)
  local _, line_index = before:gsub('\n', '')
  local line_start = before:match('.*\n()') or 1
  local position = { line = line_index, character = offset - line_start }
  return { uri = uri, range = { start = position, ['end'] = position } }
end

---@return string code between the end of the last statement or block and the offset
local function statement_before(code, offset)
  local first = offset
  while first > 1 and not code:find('^[;{}]', first - 1) do
    first = first - 1
  end
  return code:sub(first, offset - 1)
end

-- Declarations

---@param first integer start of the search
---@return integer? offset of the name in the next declaration of the type
local function find_type(code, name, first)
  local nearest
  for _, keyword in ipairs(type_keywords) do
    local offset = code:match('%f[%w_]' .. keyword .. '%s+()' .. word_pattern(name), first)
    if offset and (not nearest or offset < nearest) then
      nearest = offset
    end
  end
  return nearest
end

-- A `>` after a space is an operator.
---@return boolean
local function has_type_before(before)
  local word = before:match('([%w_]+)%s+$')
  if word then
    return not expression_keywords[word]
  end
  return before:find('[%w_>%]?]>%s+$') ~= nil or before:find('%]%s+$') ~= nil or before:find('%.%.%.%s*$') ~= nil
end

---@param first integer
---@param last integer position of the last character of the name
---@return boolean
local function is_member_declaration(code, first, last, is_method)
  local before = statement_before(code, first):gsub('%b()', '')
  -- A later name in `int a = 1, b = 2;` comes after an `=` too.
  if before:find('[.@]%s*$') or (before:find('=', 1, true) and not before:find(',%s*$')) then
    return false
  end
  local is_call_like = code:find('^%s*%(', last + 1) ~= nil
  if is_method then
    return is_call_like
  end
  -- An enum constant can have arguments and a body.
  return is_call_like and not has_type_before(before) or code:find('^%s*[=;,:{}%[]', last + 1) ~= nil
end

---@param type_offset integer
---@param is_method boolean a method or a constructor, not a field or an enum constant
---@return integer[] offsets of the declarations directly in the body of the type
local function find_members(code, type_offset, name, is_method)
  local members = {}
  local pattern = word_pattern(name)
  local bracket = code:find('{', type_offset, true)
  local first, last = code:find(pattern, bracket or #code)
  local depth = 0
  while first and bracket do
    if first < bracket then
      if depth == 1 and is_member_declaration(code, first, last, is_method) then
        table.insert(members, first)
      end
      first, last = code:find(pattern, last + 1)
    else
      depth = depth + (code:find('^[{(]', bracket) and 1 or -1)
      if depth == 0 then
        break
      end
      bracket = code:find('[{}()]', bracket + 1)
    end
  end
  return members
end

---@param signature string
---@return integer[] the overloads with the parameter types of the signature, or all if none has them
local function select_by_signature(code, overloads, name, signature)
  local wanted = sources.signature_key(signature, name)
  local matching = vim.tbl_filter(function(offset)
    return sources.signature_key(code:match('^[%w_]+%s*%b()', offset) or '', name) == wanted
  end, overloads)
  return #matching > 0 and matching or overloads
end

---@return string[]
local function split_parentheses(code, name_offset)
  local content = code:match('^[%w_]+%s*(%b())', name_offset) or code:match('^[%w_]+%s*%b<>%s*(%b())', name_offset) or '()'
  -- A comparison or a shift is not the start of type arguments.
  return sources.split_parameters((content:sub(2, -2):gsub('%s[<>]+=?%s', ' ')))
end

---@param use_offset integer call of the method or the constructor
---@return integer[] the overloads that accept the number of arguments
local function select_by_argument_count(code, overloads, use_offset)
  local argument_count = #split_parentheses(code, use_offset)
  local fixed, variable = {}, {}
  for _, offset in ipairs(overloads) do
    local parameters = split_parentheses(code, offset)
    if #parameters > 0 and parameters[#parameters]:find('...', 1, true) then
      if argument_count >= #parameters - 1 then
        table.insert(variable, offset)
      end
    elseif #parameters == argument_count then
      table.insert(fixed, offset)
    end
  end
  -- Java also prefers an overload without variable arguments.
  return #fixed > 0 and fixed or variable
end

-- Hover

-- The text before the signature can contain code blocks. The fence of the signature is then longer.
---@return string? signature
local function find_signature(markdown)
  local signature
  local longest_fence = ''
  for fence, block in ('\n' .. markdown):gmatch('\n(```+)java\n(.-)\n%1') do
    if #fence > #longest_fence then
      longest_fence, signature = fence, block
    end
  end
  return signature
end

---@param hover lsp.Hover?
---@return { first_line: string, signature: string, is_enum_constant: boolean }?
local function parse_hover(hover)
  local markdown = vim.tbl_get(hover or {}, 'contents', 'value')
  local signature = type(markdown) == 'string' and find_signature(markdown)
  if not signature then
    return nil
  end
  return {
    first_line = markdown:match('^[^\n]*'),
    signature = blank_ignored(signature),
    is_enum_constant = signature:find('Enum constant ordinal', 1, true) ~= nil,
  }
end

---@return string? name of the type that the signature declares, for example `Outer.Nested`
local function declared_type(signature, symbol)
  for _, keyword in ipairs(type_keywords) do
    for name in signature:gmatch('%f[%w_]' .. keyword .. '%s+([%w_.]+)') do
      if name:match('[^.]+$') == symbol then
        return name
      end
    end
  end
  return nil
end

---@return { uri: string, line_index: integer, character: integer }?
local function parse_class_link(first_line)
  local arguments = first_line:match('^From class: %[.-%]%(command:jetbrains%.navigateToLocation%?([^)]*)%)')
  local uri, line_index, character = vim.uri_decode(arguments or ''):match('^%["([^"]+)",(%d+),(%d+)%]$')
  -- The link of a library without sources is a class file.
  if not uri or not (vim.endswith(uri, '.java') or vim.endswith(uri, '.kt')) then
    return nil
  end
  return { uri = uri, line_index = tonumber(line_index), character = tonumber(character) }
end

---@return lsp.Location[]?
local function find_in_linked_class(link, parsed, symbol)
  local code = read_code(sources.local_path(link.uri))
  if not code then
    return nil
  end
  local class_offset = to_offset(code, link.line_index, link.character)
  local is_method = not parsed.is_enum_constant and parsed.signature:find(word_pattern(symbol) .. '%s*%(') ~= nil
  local members = find_members(code, class_offset, symbol, is_method)
  if is_method and #members > 1 then
    members = select_by_signature(code, members, symbol, parsed.signature)
  end
  -- For example a constructor that the class does not declare
  if #members == 0 then
    members = { class_offset }
  end
  return vim.tbl_map(function(offset)
    return location_at(link.uri, code, offset)
  end, members)
end

---@param type_name string for example `Outer.Nested`
---@return lsp.Location?
local function find_type_in_root(source_root, package_name, type_name)
  if #sources.roots_with_package({ source_root }, package_name) == 0 then
    return nil
  end
  local directory, uri_for = sources.open_sources(source_root)
  local names = vim.split(type_name, '.', { plain = true })
  local paths = vim.tbl_map(function(file)
    return file.path
  end, sources.package_files({ directory }, package_name))
  -- The file can be `DoNotInline.jvm.kt`. `commonMain` can have only the `expect` declaration.
  local own_file_pattern = '/' .. names[1] .. '%.[^/]*$'
  local function sort_key(path)
    return (path:find(own_file_pattern) and '0' or '1') .. (path:find('/commonMain/', 1, true) and '1' or '0') .. path
  end
  table.sort(paths, function(first, second)
    return sort_key(first) < sort_key(second)
  end)
  for _, path in ipairs(paths) do
    local code = read_code(path)
    local offset = code and 1
    for _, name in ipairs(names) do
      offset = offset and find_type(code, name, offset)
    end
    if offset then
      return location_at(uri_for(path), code, offset)
    end
  end
  return nil
end

---@return lsp.Location[]?
local function find_type_in_package(package_name, type_name, document_root, root_dir)
  local source_roots = { document_root }
  vim.list_extend(source_roots, sources.source_roots(root_dir))
  for _, source_root in ipairs(source_roots) do
    local location = find_type_in_root(source_root, package_name, type_name)
    if location then
      return { location }
    end
  end
  return nil
end

---@param code string code of the document
---@return string? package_name
---@return string? type_name for example `Outer.Nested`
local function find_imported_type(code, use_offset, symbol)
  local qualifier = code:sub(1, use_offset - 1):match('([%w_]+)%.$')
  local imported = code:match('\nimport%s+([%w_.]+%.' .. (qualifier or symbol) .. ')%s*;') or code:match('\nimport%s+static%s+([%w_.]+%.' .. symbol .. ')%s*;')
  if not imported then
    return nil
  end
  local full_name = qualifier and not vim.endswith(imported, '.' .. symbol) and imported .. '.' .. symbol or imported
  -- A package name starts with a lowercase letter, and a class name with an uppercase letter.
  return full_name:match('^([%l%d_.]+)%.(%u.*)$')
end

---@return lsp.Location[]?
local function find_from_hover(hover, document, root_dir)
  local parsed = parse_hover(hover)
  if not parsed then
    return nil
  end
  local link = parse_class_link(parsed.first_line)
  if link then
    return find_in_linked_class(link, parsed, document.symbol)
  end
  local type_name = declared_type(parsed.signature, document.symbol)
  if not type_name then
    return nil
  end
  local package_name = parsed.first_line:match('^From package: `([%w_.]+)`')
  if not package_name then
    package_name, type_name = find_imported_type(document.code, document.use_offset, document.symbol)
  end
  return package_name and find_type_in_package(package_name, type_name, document.source_root, root_dir)
end

-- Enclosing scopes

---@return { offset: integer, class_name: string?, is_class: boolean }[] blocks that contain the offset, from the outside in
local function enclosing_blocks(code, offset)
  local braces = {}
  for position, brace in code:sub(1, offset - 1):gmatch('()([{}])') do
    if brace == '{' then
      table.insert(braces, position)
    else
      table.remove(braces)
    end
  end
  return vim.tbl_map(function(position)
    local header = statement_before(code, position)
    local class_name
    for _, keyword in ipairs(type_keywords) do
      class_name = class_name or header:match('%f[%w_]' .. keyword .. '%s+([%w_]+)')
    end
    local is_anonymous = header:find('%f[%w_]new%s+[%w_.<>,%s?%[%]]+%b()%s*$') ~= nil
    return { offset = position, class_name = class_name, is_class = class_name ~= nil or is_anonymous }
  end, braces)
end

-- For example the text before `b` in `int a = f(1, 2), b;`
---@param statement string
---@return boolean
local function is_declaration_list(statement)
  local text = statement:gsub('%b()', ''):gsub('%b<>', ''):gsub('^.*%(', ''):gsub('^%s*final%s', '')
  local first_word = text:match('^%s*([%w_.]+)[%[%]]*%s+[%w_]+%s*[=,%[]')
  return first_word ~= nil and not expression_keywords[first_word] and text:find(',%s*$') ~= nil
end

---@return boolean
local function is_local_declaration(code, first, last)
  local before = statement_before(code, first)
  if code:find('^%s*[=;,:)%[]', last + 1) and not code:find('^%s*==', last + 1) and (has_type_before(before) or is_declaration_list(before)) then
    return true
  end
  if code:find('^%s*%->', last + 1) then
    return not before:find('%f[%w_]case%s+$')
  end
  return before:find('[(,]%s*$') ~= nil and code:find('^[%w_,%s]*%)%s*%->', last + 1) ~= nil
end

-- A parameter or a loop variable is visible only in the block or the statement after its parentheses.
-- The variable of a pattern can be visible after it: `if (!(a instanceof B b)) { return; }`.
---@param is_pattern boolean
---@return boolean
local function is_visible(code, declaration_end, use_offset, is_pattern)
  local between = code:sub(declaration_end + 1, use_offset - 1):gsub('%b{}', ';'):gsub('%b()', '')
  if between:find('}', 1, true) then
    return false
  end
  local after_parentheses = between:match('%)([^{]*)')
  return is_pattern or not after_parentheses or not after_parentheses:find(';', 1, true)
end

---@param first_offset integer start of the member that contains the use
---@return integer? offset of the last declaration of a local variable or a parameter
local function find_local(code, name, first_offset, use_offset)
  local pattern = word_pattern(name)
  local offset
  local first, last = code:find(pattern, first_offset)
  while first and first <= use_offset do
    if is_local_declaration(code, first, last) then
      local is_pattern = statement_before(code, first):find('%f[%w_]instanceof%s+[^()]*$') ~= nil
      if is_visible(code, last, use_offset, is_pattern) then
        offset = first
      end
    end
    first, last = code:find(pattern, last + 1)
  end
  return offset
end

---@return integer[]? offsets of the declarations
local function find_in_scopes(code, symbol, use_offset)
  local before = code:sub(math.max(1, use_offset - 200), use_offset - 1)
  local is_reference = before:find('::%s*$') ~= nil
  local is_this = before:find('%f[%w_]this%s*[.:]+%s*$') ~= nil
  -- `Object... name` is a declaration.
  local is_qualified = is_reference or before:find('[^.]%.%s*$') ~= nil
  if before:find('@%s*$') or is_qualified and not is_this then
    return nil
  end
  local is_new = before:find('%f[%w_]new%s+$') ~= nil
  local is_call = code:find('^[%w_]+%s*%(', use_offset) ~= nil or is_new and code:find('^[%w_]+%s*%b<>%s*%(', use_offset) ~= nil
  local blocks = enclosing_blocks(code, use_offset)
  if not (is_this or is_call or is_new) then
    local member_start
    for index, block in ipairs(blocks) do
      if block.class_name then
        -- The header of the next block has the parameters of the method.
        local position = blocks[index + 1] and blocks[index + 1].offset or use_offset
        member_start = position - #statement_before(code, position)
      end
    end
    local offset = member_start and find_local(code, symbol, member_start, use_offset)
    if offset then
      return { offset }
    end
  end
  if not is_new then
    local class_name = before:match('([%w_]+)%s*%.%s*this%s*[.:]+%s*$')
    for index = #blocks, 1, -1 do
      local block = blocks[index]
      -- The name of the class is not its constructor.
      if block.class_name == symbol and not is_call then
        break
      end
      if block.is_class and (not class_name or block.class_name == class_name) then
        local members = find_members(code, block.offset, symbol, is_call or is_reference)
        if is_call then
          members = select_by_argument_count(code, members, use_offset)
        end
        if #members > 0 then
          return members
        end
      end
    end
  end
  local type_offset = not is_this and (is_new or not is_call) and find_type(code, symbol, 1)
  if not type_offset then
    return nil
  end
  local constructors = is_new and is_call and select_by_argument_count(code, find_members(code, type_offset, symbol, true), use_offset) or {}
  return #constructors > 0 and constructors or { type_offset }
end

---@param hover lsp.Hover? hover of the server at the position of the request
---@param params lsp.TextDocumentPositionParams
---@param symbol string name at the position
---@param lines string[] lines of the document
---@param source_root string sources jar or directory of the document
---@return lsp.Location[]?
function M.definition(hover, params, symbol, lines, source_root, root_dir)
  local code = blank_ignored(table.concat(lines, '\n'))
  local position = to_offset(code, params.position.line, params.position.character)
  -- The position can be inside the name.
  local use_offset = position - #code:sub(math.max(1, position - 200), position - 1):match('[%w_]*$')
  local document = { code = code, symbol = symbol, use_offset = use_offset, source_root = source_root }
  local locations = find_from_hover(hover, document, root_dir)
  if locations then
    return locations
  end
  local offsets = find_in_scopes(code, symbol, use_offset)
  return offsets and vim.tbl_map(function(offset)
    return location_at(params.textDocument.uri, code, offset)
  end, offsets)
end

return M
