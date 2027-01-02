-- Run from the repo root: nvim --clean --headless -l integrations/neovim/tests/java_lookup_spec.lua
local plugin_root = vim.fs.dirname(vim.fs.dirname(vim.fn.fnamemodify(debug.getinfo(1, 'S').source:sub(2), ':p')))
vim.opt.runtimepath:prepend(plugin_root)
package.path = plugin_root .. '/lua/?.lua;' .. plugin_root .. '/lua/?/init.lua;' .. package.path

local work_dir = vim.fn.resolve(vim.fn.tempname())
vim.env.KOTLIN_LSP_CACHE = work_dir .. '/cache'
vim.env.XDG_CACHE_HOME = work_dir .. '/xdg-cache'
local root_dir = work_dir .. '/project'

---@param path string
---@param text string
local function write(path, text)
  vim.fn.mkdir(vim.fs.dirname(path), 'p')
  vim.fn.writefile(vim.split(text, '\n'), path)
end

---@param files table<string, string> text by path in the jar
---@return string path
local function create_jar(name, files)
  local directory = work_dir .. '/' .. name
  for path, text in pairs(files) do
    write(directory .. '/' .. path, text)
  end
  local jar = directory .. '-sources.jar'
  local result = vim.system({ 'zip', '-q', '-r', jar, '.' }, { cwd = directory, text = true }):wait()
  assert(result.code == 0, 'zip failed: ' .. result.stderr)
  return jar
end

local sdk = work_dir .. '/sdk/sources/android-36'
write(
  sdk .. '/android/view/View.java',
  [[
package android.view;

/** class View is not declared here. */
public class View {
    public interface OnClickListener {
        void onClick(View view);
    }
}]]
)

local library = create_jar('library', {
  ['com/example/Shape.java'] = [[
package com.example;

public class Shape<T> {
    // public void draw(int width) { is a comment
    private static final String TEXT = "public void draw(int width) {";

    enum Kind {
        ROUND(1),
        FLAT { };

        Kind(int sides) { }

        Kind() { }
    }

    private int width = 1, height = 2;

    public int width() { return width; }

    public void draw(int width) {
        draw(width, "a, b");
    }

    public void draw(@NonNull final java.util.List<String> names, int[] sizes) { }

    public Shape() { }

    public Shape(int size) { }

    static class Empty { }
}]],
  ['com/example/Use.java'] = [[
package com.example;

import androidx.annotation.DoNotInline;
import androidx.annotation.RestrictTo;

@DoNotInline
@RestrictTo(RestrictTo.Scope.LIBRARY)
class Use extends Base {
    private int size = 1;
    private Use next;

    void run(int count, String label) {
        for (int index = 0; index < count; index++) { log(index); }
        for (int index = 9; index > count; index--) { log(index); }
        int first = log(1, 2), second = 3;
        each((key, value) -> log(key, value));
        log(second, label);
        this.size = count;
        log(size);
        next.size = 2;
        log(count >> 1, size);
        new Inner() {
            void log(String text) { log(1); }
        };
        new Inner(size);
        new Box<>(size);
        other.inherited();
        each(Base::second);
        each(this::print);
        if (!(other instanceof Base base)) { return; }
        log(base);
        for (int size = 0; size < 3; size++) { log(0); }
        save(size);
        each(next -> log(next));
        save(next);
    }

    void print(Object... values) { log(values); }

    int log(int value) { return value; }

    int log(int value, Object... others) { return value; }

    static class Box<T> {
        Box(T value) { }
    }

    class Inner {
        private int size;
        private Inner parent;

        Inner() { }

        Inner(int size) { this.size = size; Use.this.size = size; }
    }
}]],
  ['com/example/Base.java'] = [[
package com.example;

class Base {
    void inherited() { }

    void second() { }
}]],
})

-- The files are in a top folder that is not part of the package.
local annotations = create_jar('annotations', {
  ['jvmMain/androidx/annotation/DoNotInline.jvm.kt'] = 'package androidx.annotation\n\npublic annotation class DoNotInline',
  ['commonMain/androidx/annotation/DoNotInline.kt'] = 'package androidx.annotation\n\npublic expect annotation class DoNotInline()',
  ['commonMain/androidx/annotation/RestrictTo.kt'] = 'package androidx.annotation\n\npublic annotation class RestrictTo(val value: Scope) {\n  public enum class Scope { LIBRARY }\n}',
})

write(
  ('%s/%s/library-sources/workspace.json'):format(vim.env.KOTLIN_LSP_CACHE, vim.fn.sha256(root_dir):sub(1, 12)),
  vim.json.encode({
    libraries = vim.tbl_map(function(source_root)
      return { name = source_root, roots = { { path = source_root .. '.classes.jar' }, { path = source_root, type = 'SOURCES' } } }
    end, { library, annotations, sdk }),
  })
)

local sources = require 'kotlin_lsp_android.sources'
require('kotlin_lsp_android.jar').setup(function()
  return root_dir
end)

local function uri_in(source_root, path)
  return source_root == sdk and vim.uri_from_fname(sdk .. '/' .. path) or ('jar://%s!/%s'):format(source_root, path)
end

local shape_uri = uri_in(library, 'com/example/Shape.java')
local use_uri = uri_in(library, 'com/example/Use.java')

---@param text string part of a line of the document
---@param name string name in the text
---@return integer line_index
---@return integer character
local function position_of(uri, text, name)
  local bufnr = vim.uri_to_bufnr(uri)
  vim.fn.bufload(bufnr)
  for index, line in ipairs(vim.api.nvim_buf_get_lines(bufnr, 0, -1, false)) do
    local start = line:find(text, 1, true)
    if start then
      return index - 1, line:find(name, start, true) - 1
    end
  end
  error(('%s has no text %q'):format(uri, text))
end

---@param markdown string? hover contents
---@return string[] results as `<uri>:<line number>`
local function definition_at(uri, text, name, markdown)
  local line_index, character = position_of(uri, text, name)
  local params = { textDocument = { uri = uri }, position = { line = line_index, character = character } }
  local hover = markdown and { contents = { kind = 'markdown', value = markdown } }
  return vim.tbl_map(function(location)
    return ('%s:%d'):format(location.uri, location.range.start.line + 1)
  end, sources.to_sources({}, params, root_dir, nil, { hover = hover }) or {})
end

---@param results string[]
---@param uri string
---@param texts string[] one line of the file for each result
local function assert_lines(description, results, uri, texts)
  local wanted = vim.tbl_map(function(text)
    return ('%s:%d'):format(uri, position_of(uri, text, text) + 1)
  end, texts)
  assert(vim.deep_equal(results, wanted), ('%s = %s, want %s'):format(description, vim.inspect(results), vim.inspect(wanted)))
end

---@return string first line of the hover of a member
local function from_class(class_name, uri, text, name)
  local line_index, character = position_of(uri, text, name)
  local arguments = vim.uri_encode(vim.json.encode({ uri, line_index, character }), 'rfc2396')
  return ('From class: [`%s`](command:jetbrains.navigateToLocation?%s)'):format(class_name, arguments)
end

local function java_block(signature, fence)
  fence = fence or '```'
  return ('\n%sjava\n%s\n%s\n'):format(fence, signature, fence)
end

local shape = from_class('com.example.Shape<T>', shape_uri, 'public class Shape', 'Shape')
local other_link = from_class('com.example.Base', uri_in(library, 'com/example/Base.java'), 'class Base', 'Base')

-- The uses of the names in the hover results
local calls_uri = uri_in(
  create_jar('calls', {
    ['com/other/Calls.java'] = [[
package com.other;

class Calls {
    Object all = { shape.draw(1), new Shape(2), new Empty(), Kind.ROUND, new View.OnClickListener(), View.X, shape.width, shape.height };
}]],
  }),
  'com/other/Calls.java'
)

-- Members
local draw_width = shape .. java_block('public void draw(\n    int width\n)') .. '\n---\n\n See ' .. other_link
assert_lines('overload with one parameter', definition_at(calls_uri, 'draw(1)', 'draw', draw_width), shape_uri, { '    public void draw(int width) {' })
local draw_names = shape .. java_block('public void draw(\n    @NonNull List<String> names,\n    int[] sizes\n)')
assert_lines('overload with annotated parameters', definition_at(calls_uri, 'draw(1)', 'draw', draw_names), shape_uri, { 'public void draw(@NonNull' })
local draw_unknown = shape .. java_block('public void draw(\n    long other\n)')
assert_lines('unknown overload', definition_at(calls_uri, 'draw(1)', 'draw', draw_unknown), shape_uri, { '    public void draw(int width) {', 'public void draw(@NonNull' })
assert_lines('constructor', definition_at(calls_uri, 'Shape(2)', 'Shape', shape .. java_block('public Shape(\n    int size\n)')), shape_uri, { 'public Shape(int size)' })
local empty = from_class('com.example.Shape.Empty', shape_uri, 'static class Empty', 'Empty')
assert_lines('undeclared constructor', definition_at(calls_uri, 'Empty()', 'Empty', empty .. java_block('public Empty()')), shape_uri, { 'static class Empty' })
local kind = from_class('com.example.Shape.Kind', shape_uri, 'enum Kind', 'Kind')
assert_lines('enum constant', definition_at(calls_uri, 'ROUND', 'ROUND', kind .. java_block('Kind ROUND()\n// Enum constant ordinal: 0')), shape_uri, { 'ROUND(1)' })
assert_lines('field with the name of a method', definition_at(calls_uri, 'shape.width', 'width', shape .. java_block('private int width')), shape_uri, { 'int width = 1' })
assert_lines('second field of a declaration', definition_at(calls_uri, 'shape.height', 'height', shape .. java_block('private int height')), shape_uri, { 'int width = 1' })

-- Types
local view_uri = uri_in(sdk, 'android/view/View.java')
local view_hover = 'From package: `android.view`' .. java_block('@UiThread \npublic class View')
assert_lines('type of another library', definition_at(calls_uri, 'View.X', 'View', view_hover), view_uri, { 'public class View' })
local listener_hover = 'From package: `android.view`' .. java_block('public static interface View.OnClickListener')
assert_lines('nested type', definition_at(calls_uri, 'OnClickListener', 'OnClickListener', listener_hover), view_uri, { 'interface OnClickListener' })

-- The hover of a Kotlin annotation has no package. Its text can contain a code block.
local annotation_hover = 'Denotes a method.\n```java\n@DoNotInline class Example\n```' .. java_block('public @interface DoNotInline', '````')
assert_lines(
  'Kotlin annotation',
  definition_at(use_uri, '@DoNotInline', 'DoNotInline', annotation_hover),
  uri_in(annotations, 'jvmMain/androidx/annotation/DoNotInline.jvm.kt'),
  { 'annotation class' }
)
assert_lines(
  'nested type of a Kotlin annotation',
  definition_at(use_uri, 'RestrictTo.Scope', 'Scope', java_block('public static final enum Scope', '````'):sub(2)),
  uri_in(annotations, 'commonMain/androidx/annotation/RestrictTo.kt'),
  { 'enum class Scope' }
)

-- Local variables and parameters
assert_lines('parameter', definition_at(use_uri, 'log(second, label)', 'label', java_block('String label'):sub(2)), use_uri, { 'void run(' })
assert_lines('variable of the first loop', definition_at(use_uri, 'index < count', 'index'), use_uri, { 'int index = 0' })
assert_lines('variable of the second loop', definition_at(use_uri, 'index > count', 'index'), use_uri, { 'int index = 9' })
assert_lines('second variable of a declaration', definition_at(use_uri, 'log(second, label)', 'second'), use_uri, { 'int first' })
assert_lines('lambda parameter', definition_at(use_uri, 'log(key, value)', 'value'), use_uri, { 'each((key' })
assert_lines('variable of a pattern', definition_at(use_uri, 'log(base)', 'base'), use_uri, { 'instanceof Base base' })
assert_lines('variable arguments', definition_at(use_uri, 'log(values)', 'values'), use_uri, { 'void print(' })
assert_lines('declaration of variable arguments', definition_at(use_uri, 'Object... values', 'values'), use_uri, { 'void print(' })

-- Members of the same file, with no hover
assert_lines('field after a loop with the same name', definition_at(use_uri, 'save(size)', 'size'), use_uri, { 'int size = 1' })
assert_lines('field after a lambda with the same name', definition_at(use_uri, 'save(next)', 'next'), use_uri, { 'private Use next' })
assert_lines('method reference after this', definition_at(use_uri, 'this::print', 'print'), use_uri, { 'void print(' })
assert_lines('field', definition_at(use_uri, 'log(size)', 'size'), use_uri, { 'int size = 1' })
assert_lines('field after this', definition_at(use_uri, 'this.size = count', 'size'), use_uri, { 'int size = 1' })
assert_lines('field of the inner class', definition_at(use_uri, '{ this.size = size', 'size'), use_uri, { '        private int size;' })
assert_lines('field of the outer class', definition_at(use_uri, 'Use.this.size', 'size'), use_uri, { 'int size = 1' })
assert_lines('method with one argument', definition_at(use_uri, 'log(size)', 'log'), use_uri, { 'int log(int value) {' })
assert_lines('method with variable arguments', definition_at(use_uri, 'log(count >> 1, size)', 'log'), use_uri, { 'int log(int value, Object' })
assert_lines('method of an anonymous class', definition_at(use_uri, '{ log(1)', 'log'), use_uri, { 'void log(String text)' })
assert_lines('constructor of an inner class', definition_at(use_uri, 'new Inner(size)', 'Inner'), use_uri, { '        Inner(int size)' })
assert_lines('constructor of a generic class', definition_at(use_uri, 'new Box<>(size)', 'Box'), use_uri, { 'Box(T value)' })
assert_lines('class inside itself', definition_at(use_uri, 'private Inner parent', 'Inner'), use_uri, { 'class Inner' })
assert_lines('class of the file', definition_at(use_uri, 'private Use next', 'Use'), use_uri, { 'class Use' })

-- Name lookup
assert_lines('method reference with the name of a variable', definition_at(use_uri, 'Base::second', 'second'), uri_in(library, 'com/example/Base.java'), { 'void second()' })
assert_lines('name with no scope', definition_at(use_uri, 'other.inherited()', 'inherited'), uri_in(library, 'com/example/Base.java'), { 'void inherited()' })
for _, markdown in ipairs({
  'From class: [`A`](command:jetbrains.navigateToLocation?%5B)' .. java_block('void inherited()'),
  'From class: [`A`](command:jetbrains.navigateToLocation?%5B%22file%3A%2F%2F%2Fmissing.java%22%2C1%2C1%5D)' .. java_block('void inherited()'),
  'From class: [`A`](command:jetbrains.navigateToLocation?%5B%22jar%3A%2F%2F%2Fmissing.jar!%2FA.class%22%2C1%2C1%5D)' .. java_block('void inherited()'),
  'another format',
}) do
  assert_lines('name after ' .. markdown, definition_at(use_uri, 'other.inherited()', 'inherited', markdown), uri_in(library, 'com/example/Base.java'), { 'void inherited()' })
end

vim.fn.delete(work_dir, 'rf')
print 'java_lookup_spec: ok'
