# Usage

## Shared server

All worktrees of a git repo use one kotlin-lsp server, because each server needs gigabytes of memory.
The first client starts it. Each worktree keeps its own variant, library versions, JDK, and index. A
submodule and a project outside git have their own server.

If one worktree crashes the server, the clients of all worktrees lose the connection. Neovim and
Claude Code then reconnect by themselves. Neovim stops after 3 reconnects of a root in 10 minutes. To
give a worktree its own server, set [`shared-server=false`](config.md#root-properties) in it.

Run kotlin-lsp only through kotlin-lsp-android. At a server start, the binary removes each kotlin-lsp
index that it did not record. It also removes the caches of deleted worktrees, see
[Removal of old caches](architecture.md#removal-of-old-caches).

## Variants

| Command | Effect |
| --- | --- |
| `:AndroidVariant <name>` | Sets the variant. Completion lists the variants. |
| `:AndroidVariant` | Shows a picker (`vim.ui.select`) with the variants. |
| `kotlin-lsp variant list` | Prints the variants of the project in the current directory. |
| `kotlin-lsp variant set <name>` | Saves the variant and runs Gradle for the library sources and the `R` classes. If the server that the last client of the root used still runs, it also starts an import with the variant and waits for its end. The same variant again starts no import. |

`:AndroidVariant` works in the root of the current buffer and shows a message at the end of the
change. `variant list` fails until the first Gradle run of the root ends. The server keeps running
during `set`. All clients of the root stay connected and get the new variant. Other worktrees keep
their variant.

With no `variant set`, each app has the default variant of its build, as in Android Studio. To change it,
use `isDefault` in the build script. After `variant set <name>`, each app that has the variant gets it.
The libraries get the variants that the app uses, so their variant can have another name. For the full
rules, see [Variant selection](architecture.md#variant-selection).

The variant also applies if the Gradle run or the import fails. The command then shows the error, and
kotlin-lsp imports again after the fix.

## Warm-up

`kotlin-lsp warmup` starts the server of the root of the current folder and waits for the import and
the indexing. If the import found an [old variant selection](architecture.md#old-selection), it also
waits for one more Gradle run and import. To run it at each `cd` in fish, put this in `~/.config/fish/conf.d/`:

```fish
function __kotlin_lsp_warmup --on-variable PWD
    set -l top (git rev-parse --show-toplevel 2>/dev/null); or return
    test "$top" = "$__kotlin_lsp_warmup_top"; and return
    set -g __kotlin_lsp_warmup_top $top
    command kotlin-lsp warmup >/dev/null 2>&1 &
    disown
end
__kotlin_lsp_warmup
```

The command does nothing for a root that the running server already opened, or for a new clone, which
has no cache folder. Warm-ups of different roots run one at a time, because parallel imports compete
for the CPU.

If the main worktree has a cache, a new linked worktree gets a copy of it at its first start. Then
this start needs no Gradle run for library sources and no new index, and the warm-up also works for it. If
the two worktrees use different servers, for example with `shared-server=false` in only one of them, a
worktree on the shared server builds a new index.

kotlin-lsp runs a full import when the first client of a worktree connects, also with a warm cache.
During this import, LSP calls still get answers, in about 5 s (median).

## Restart after an update

After an update of kotlin-lsp or of this binary, the running servers and clients still use the old
version. `kotlin-lsp restart` stops the servers of all repos, from any folder, and prints the
worktrees of each server:

```fish
brew upgrade kotlin-lsp; and kotlin-lsp restart
```

Neovim and Claude Code reconnect by themselves and start the new version. Other LSP clients can need a
restart. A server with no client starts again at its next use.

## Error messages after an update

The binary uses internal APIs of the Android Gradle plugin, Gradle, the Kotlin and KSP plugins, and
kotlin-lsp. If an update breaks one of them, the import still succeeds. For most of them, the editor
shows an error with the lost feature, the API, the version, and the cause.

## Gradle scripts

kotlin-lsp does not analyze `.gradle.kts` files
([LSP-2174](https://youtrack.jetbrains.com/issue/LSP-2174)). In these files, the Neovim plugin
answers go to definition, hover, and references with a name lookup. For the differences from a
compiler resolution, see [Limits](limits.md#gradle-scripts).
