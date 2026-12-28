# kotlin-lsp-android

`kotlin-lsp-android` helps Kotlin and Android projects in Neovim. It also has a plugin for
Claude Code.

- A jump from project code into an Android library, the Android SDK, or the Gradle API opens the
  source file, not a `.class` stub.
- A new Android resource shows in `R` without a build, and a jump from its name opens the XML.
- Dynamic feature and test modules work like app modules.
- Go to definition, hover, and references also work in `.gradle.kts` files.
- You can select the Android build variant.

The repo only works around kotlin-lsp. It does not fix or patch it.

```mermaid
flowchart LR
  neovim["Neovim plugin"] -->|"LSP"| binary["kotlin-lsp-android binary"]
  claude["Claude Code plugin"] -->|"LSP"| binary
  other["Other LSP client"] -->|"LSP"| binary
  binary -->|"LSP"| server["kotlin-lsp server, one for each git repo"]
```

The binary is installed on PATH as `kotlin-lsp`. LSP clients start it with no change.

## Requirements

- The `kotlin-lsp` server from Homebrew. [docs/config.md](docs/config.md#environment-variables) tells
  how to use another one.
- Gradle 9 or later in the projects. With an older Gradle, the projects get no library sources, no
  `R` updates, and no support for dynamic feature and test modules.
- A Gradle wrapper (`gradlew`) in each project root.
- Neovim 0.11 or later, with `zip`, `unzip`, and `rg` on PATH.
- Go and the Xcode command line tools, to build the binary.
- The `android` CLI on PATH, for the background download of the Android SDK sources.
- Java 17 or later, for the model of the `.gradle.kts` files: the JDK of the `java-home` key or of
  `JAVA_HOME`, or else `java` on PATH.

## Install

Build the binary as `kotlin-lsp`, in a folder that is on PATH before `/opt/homebrew/bin`:

```sh
git clone https://github.com/AlexKrupa/kotlin-lsp-android.git ~/src/kotlin-lsp-android
cd ~/src/kotlin-lsp-android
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

1. Add the marketplace and install the plugin:

   ```sh
   claude plugin marketplace add ~/src/kotlin-lsp-android/integrations
   claude plugin install kotlin-lsp-android@kotlin-lsp-android
   ```

2. Keep `kotlin-lsp@claude-plugins-official` disabled. With both plugins, Claude Code has two
   servers for Kotlin files.

Agents often use grep for Kotlin symbols. The
[Claude Code integration](integrations/claude-code/README.md#agent-instructions) has a rule for the
instructions of your projects that tells them to use the `LSP` tool.

## Use

In Neovim, `:AndroidVariant` shows a picker with the build variants, and `:AndroidVariant <name>` sets
one.

In a shell, in the folder of a project:

```sh
kotlin-lsp variant list        # The variants of the project
kotlin-lsp variant set <name>  # Select a variant
kotlin-lsp warmup              # Start the server and wait for the import and the indexing
kotlin-lsp restart             # Stop all servers, for example after an update
```

In a new clone, open a Kotlin file in the editor first and wait for the import. Before that,
`variant` fails and `warmup` does nothing. [Usage](docs/usage.md) has the details.

## Configure

The optional file `.kotlin-lsp.properties` in a project root has its settings:

```properties
heap=6g
java-home=/Library/Java/JavaVirtualMachines/zulu-21.jdk/Contents/Home
```

[docs/config.md](docs/config.md) has all keys and the environment variables.

## Docs

- [Usage](docs/usage.md): shared server, variants, warm-up, restart, `.gradle.kts` files
- [Config](docs/config.md): keys of `.kotlin-lsp.properties`, environment variables
- [Limits](docs/limits.md): what does not work, and why
- [Claude Code integration](integrations/claude-code/README.md): agent instructions, plugin update
- [Architecture](docs/architecture.md): processes, cache folder, imports, measurements
- [Development](docs/development.md): code folders, tests
