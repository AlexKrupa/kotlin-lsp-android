# kotlin-lsp-android

`kotlin-lsp-android` helps Kotlin and Android projects in Neovim. A jump from project code into an
Android library, the Android SDK, or the Gradle API opens the source file, not a `.class` stub. A new
Android resource shows in `R` without a build, and a jump from its name opens the XML. Dynamic feature
and test modules work like app modules. Go to definition, hover, and references also work in
`.gradle.kts` files. You can select the Android build variant.

The repo has three parts:

- A Go binary. It sits between an LSP client and one shared `kotlin-lsp` server for each git repo,
  with all its worktrees.
- A small Neovim plugin. It opens `jar:` buffers, looks up names in `.gradle.kts` files, and adds
  the command `:AndroidVariant`.
- A Claude Code plugin. It starts the binary for Kotlin files.

The binary is installed on PATH as `kotlin-lsp`. Neovim and other LSP clients start it with no
change.

The repo only works around kotlin-lsp. It does not fix or patch it.

## Requirements

- The `kotlin-lsp` server from Homebrew: `/opt/homebrew/bin/kotlin-lsp`. The environment variable
  `KOTLIN_LSP_SERVER` sets another path.
- Gradle 9 or later in the projects. With an older Gradle, the projects get no library sources, no
  `R` updates, and no support for dynamic feature and test modules.
- A Gradle wrapper (`gradlew`) in each project root.
- Neovim 0.11 or later, with `zip`, `unzip`, and `rg` on PATH.
- Go and the Xcode command line tools, to build the binary.
- The `android` CLI on PATH, for the background download of the Android SDK sources.
- Java 17 or later, for the model of the `.gradle.kts` files: the JDK of the `java-home` key or
  of `JAVA_HOME`, or else `java` on PATH.

## Install

Build the binary as `kotlin-lsp`, in a folder that is on PATH before `/opt/homebrew/bin`:

```sh
go build -o ~/.local/wrappers/kotlin-lsp ./cmd/kotlin-lsp-android
```

### Neovim

1. Add the plugin with lazy.nvim. Set `executable` to the binary. Without it, the plugin takes
   `kotlin-lsp` from the PATH of Neovim, which can be the Homebrew server.

   ```lua
   {
     dir = '~/src/kotlin-lsp-android',
     config = function()
       require('kotlin_lsp_android').setup({ executable = vim.fn.expand('~/.local/wrappers/kotlin-lsp') })
     end,
   }
   ```

2. Use the plugin in the `kotlin_lsp` client configuration:

   ```lua
   vim.lsp.config('kotlin_lsp', {
     cmd = require('kotlin_lsp_android').cmd,
     root_dir = require('kotlin_lsp_android').root_dir,
   })
   ```

### Claude Code

The plugin starts `kotlin-lsp` for `.kt` and `.kts` files, with the same entry as the official
`kotlin-lsp` plugin.

1. Add the marketplace and install the plugin:

   ```sh
   claude plugin marketplace add ~/src/kotlin-lsp-android/integrations
   claude plugin install kotlin-lsp-android@kotlin-lsp-android
   ```

2. Keep `kotlin-lsp@claude-plugins-official` disabled. With both plugins, Claude Code has two
   servers for Kotlin files.

Claude Code runs a copy of the plugin. After a change of the plugin, run
`claude plugin update kotlin-lsp-android@kotlin-lsp-android`.

### Agent instructions

Without a rule, agents often use grep for Kotlin symbols. Add this rule to the instructions of
each Gradle project, for example `CLAUDE.local.md` or `AGENTS.md`. The rule works best there. In
the global instructions, agents follow it less often.

Replace `<File.kt>` with the path of a real `.kt` file of the project. Agents must be able to
read it. Without a fixed path, agents pick a file that they cannot read, or they make up a path,
and the call fails.

```md
## Kotlin navigation

Use the `LSP` tool for Kotlin names that grep can mix up: common or overloaded names, `invoke`
operators, extension functions, and names that other classes also declare. For a unique name,
grep is fine.

- Load it first: `ToolSearch` with `select:LSP`.
- You know only a name: `workspaceSymbol` with `query: "<Name>"`. Pass `<File.kt>` as
  `filePath`, and `line: 1`, `character: 1`. The result also has prefix matches: pick the exact
  name.
- `character` must point at the first letter of the name. Get `line` and `character` from
  `rg -n --column '<name>' <file>`.
- At the position of the declaration: `findReferences` for uses, `goToImplementation` for
  implementations, `incomingCalls` and `outgoingCalls` for callers and callees, `hover` for the
  type and the signature.
- `documentSymbol` gives the members of a file with their types. Use it before you read a whole
  file.
- `findReferences` gives only locations. Read the file around a line to see the call.
- Use grep only for plain text: strings, comments, XML, and `.gradle.kts` files. The server does
  not analyze `.gradle.kts` files.
```

## Usage

### Shared server

All worktrees of a git repo use one kotlin-lsp server, because each server needs gigabytes of memory.
The first client starts it. Each worktree keeps its own variant, library versions, JDK, and index. A
submodule and a project outside git have their own server.

If one worktree crashes the server, the clients of all worktrees lose the connection. Neovim and
Claude Code then reconnect by themselves. Neovim stops after 3 reconnects of a root in 10 minutes. To
give a worktree its own server, set
[`shared-server=false`](#root-properties) in it.

### Variants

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

The variant also applies if the Gradle run or the import fails. The command then shows the error, and
kotlin-lsp imports again after the fix.

### Warm-up

`kotlin-lsp warmup` starts the server of the root of the current folder and waits for the import and
the indexing. To run it at each `cd` in fish, put this in `~/.config/fish/conf.d/`:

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
has no cache folder. Warm-ups of different roots run one at a time, because parallel imports compete for the
CPU. A new linked worktree whose main worktree has a cache gets a copy of the main caches at its
first start: the cache folder and the kotlin-lsp index. Then its first start needs no Gradle run for
library sources and no new index, and the warm-up also works for it. If the main worktree uses
another server, for example with `shared-server=false` in only one of the two worktrees, a worktree
on the shared server builds a new index. kotlin-lsp still runs its own full import when the first
client of a worktree connects, also when it loads the workspace model from its cache. During this import, LSP calls still get answers, in about 5 s
(median).

At each server start, the watch process removes the cache folder and the kotlin-lsp index of a
root that no longer exists. It also removes each index folder of
`~/Library/Caches/JetBrains/IntelliJServer/workspaces` that no cache folder uses. Thus, run
kotlin-lsp only through kotlin-lsp-android. If a worktree is deleted while the server runs, for example
with `git worktree remove`, the watch process removes its cache folder and index within two minutes
after its last client exits. The server keeps running for the other worktrees. With no worktree left,
it stops within a minute. A cache folder with no `root` file is from a much older version and stays. If its server does not
run, you can delete it by hand.

### Restart after an update

After an update of kotlin-lsp or of this binary, the running servers and clients still use the old
version. `kotlin-lsp restart` stops the servers of all repos, from any folder, and prints the
worktrees of each server:

```fish
brew upgrade kotlin-lsp; and kotlin-lsp restart
```

Neovim and Claude Code reconnect by themselves and start the new version. Other LSP clients can need a
restart. A server with no client starts again at its next use.

### Error messages after an update

The binary uses internal APIs of the Android Gradle plugin, Gradle, the Kotlin and KSP plugins, and
kotlin-lsp. If an update breaks one of them, the import still succeeds. For most of them, the editor
shows an error with the lost feature, the API, the version, and the cause.

### Root properties

To configure a root, put the optional file `.kotlin-lsp.properties` in it. Each line is `key=value`. A line that starts with `#` is a comment.

```properties
heap=6g
java-home=/Library/Java/JavaVirtualMachines/zulu-21.jdk/Contents/Home
```

| Key | Value | Default |
| --- | --- | --- |
| `shared-server` | `true`: the root uses the server of its git repo. `false`: the root has its own server. | `true` |
| `heap` | Maximum heap of the server, in the format of `-Xmx`, for example `6g` or `4096m`. The binary adds `-Xmx<heap>` to `IJ_JAVA_OPTIONS` of the server, not of Gradle. For a shared server, the worktree whose client starts the server gives the value. | `4g` for the server of a git repo, if `IJ_JAVA_OPTIONS` has no `-Xmx`. Java takes heap only when it needs it. With `shared-server=false` or outside git, 2 GB from `-Xmx2048m` in the `intellij-server.vmoptions` file of Homebrew |
| `java-home` | The JDK of all Gradle runs of the root: the import of the server, the library sources, and the model of the `.gradle.kts` files. The folder must contain `bin/java`. The analysis of the code also uses this JDK, but a module with a Gradle toolchain uses the JDK of the toolchain. Each worktree has its own value. | `JAVA_HOME` of the client. Without it, kotlin-lsp takes the newest installed JDK that the Gradle version supports. |
| `idle-stop` | Time with no client before the server stops, in the format of Go durations, for example `30m` or `2h`. A shared server stops when no worktree has a client. The worktree whose client starts the server gives the value. | `1h` |

A change of `shared-server`, `heap`, or `idle-stop` applies after `kotlin-lsp restart` or the idle
stop of the server. A change of `java-home` applies at the next start of a client, and starts an
import. If the file has an unknown key or an invalid value, the client does not start and shows the
error. To use one file in all worktrees of a repo, link it into each worktree.

### Gradle scripts

kotlin-lsp does not analyze `.gradle.kts` files ([LSP-2174](https://youtrack.jetbrains.com/issue/LSP-2174)). In these files, the plugin
answers go to definition, hover, and references with a name lookup. The lookup uses the Gradle
script model, which the plugin writes with `kotlin-lsp script-model` after each import.

### Kotlin compiler options

kotlin-lsp reads the Kotlin compiler options of a module, for example the opt-ins, only from the
Gradle task `compileKotlin`. An Android module has no task with this name. Thus the init script
gives each Android module a `compileKotlin` task with the options of the `compile<Variant>Kotlin`
task of the selected variant. The server then knows the opt-ins of `optIn` and of `-opt-in` in
`freeCompilerArgs`.

## Limits

- One variant for the whole build. `kotlin-lsp` reads one variant name. Each module cannot have a
  different variant.
- In `.gradle.kts` files, the navigation is a name lookup, not a compiler resolution. A jump can
  give more than one declaration, for example all overloads. A name in a block with no known
  receiver type goes to the implicit imports, the Kotlin DSL API, and `workspace/symbol`.
- The references from `.gradle.kts` files contain only the uses that go to the same declaration. A
  use that goes to an override of the declaration is not in the list.
- Neovim does not respond during a lookup in a `.gradle.kts` file. In
  [nowinandroid](https://github.com/android/nowinandroid), the first lookup in a Neovim session
  takes about 1 s: it reads the package lists of the jars and the package of each source file. A
  next lookup takes less than 0.1 s. The references do one lookup for each match of the name, for
  example 1.8 s for the 31 matches of `namespace`.
- A new resource that a Gradle plugin generates shows only after a build.
- With `android.nonTransitiveRClass=false`, the `R` names from dependencies are errors in the editor.
- Without a `java-home` key, two clients of one worktree can have a different `JAVA_HOME`, for example
  Neovim and Claude Code. Each connection with another `JAVA_HOME` than the last one then starts a
  full import. Set `java-home` to prevent this.
- The server and its imports have the environment variables of the client that started the server, for
  example `ANDROID_HOME` or `ORG_GRADLE_PROJECT_*`. Only `JAVA_HOME` is separate for each worktree. If
  another worktree needs other values, set `shared-server=false` in it.
- After a change of the time of a build script, kotlin-lsp starts a full import, also with the
  same content. Examples are `sed -i` on all files or a `git checkout`. After an automatic import,
  the next burst of file writes, for example a mass edit, can start one more import. The binary
  cannot change this. [docs/architecture.md](docs/architecture.md#automatic-imports) has the
  details.
- macOS allows 1024 file event (FSEvents) clients for the whole system. If all are in use, the
  server cannot watch files and answers no request. Then the client shows the error
  `the server cannot watch files`, and the binary stops the server. A common cause is many
  `git fsmonitor--daemon` processes. `pgrep -fl fsmonitor--daemon` lists them.

## Code

| Folder | Content |
| --- | --- |
| `cmd/kotlin-lsp-android/` | Entry point and subcommands |
| `internal/proxy/`, `internal/lsp/` | Message copy between a client and the server |
| `internal/server/` | Choice, start, shared use, and idle stop of a server, and the cleanup |
| `internal/root/` | Gradle root of a folder |
| `internal/lockfile/`, `internal/atomicfile/` | File locks and complete file writes between processes |
| `internal/environment/` | Environment variables of the server and of Gradle |
| `internal/seed/` | Copy of the main caches for a new worktree |
| `internal/sources/` | Gradle run before the first start of a root |
| `internal/reimport/` | Import after a failed import |
| `internal/variant/`, `internal/warmup/`, `internal/scriptmodel/`, `internal/download/`, `internal/properties/` | One subcommand or one file each |
| `internal/rclass/` | `R.java` files from Android resources |
| `internal/realserver/` | Test with the real kotlin-lsp server |
| `gradle/` | Init script and Tooling API client, embedded in the binary |
| `lua/kotlin_lsp_android/` | Neovim plugin |
| `integrations/` | Claude Code marketplace and plugin |

[docs/architecture.md](docs/architecture.md) has the processes, the cache folder, and measurements.

## Tests

| Command | Runs |
| ------- | ---- |
| `make check` | `make lint`, `make test`, and `make test-lua` |
| `make lint` | [golangci-lint](https://golangci-lint.run) with `.golangci.yml` |
| `make test` | Go tests with the race detector |
| `make test-lua` | Neovim plugin tests, with no user configuration |
| `make test-gradle` | Init script tests, and the comparison of `R.java` with AGP. `ANDROID_HOME` must be set |
| `make test-server` | The binary with the installed `kotlin-lsp` server, in about 100 s. `ANDROID_HOME` must be set |

The repo relies on parts of kotlin-lsp that are not a stable API, for example log texts and
notifications. Run `make test-server` after each update of kotlin-lsp. To test a version before you
install it, set `KOTLIN_LSP_SERVER` to the `bin/intellij-server` file of the unpacked archive.
