# Development

For the processes, the cache folder, and measurements, see [Architecture](architecture.md).

## Code

| Folder | Content |
| --- | --- |
| `cmd/kotlin-lsp-android/` | Entry point and subcommands |
| `internal/proxy/`, `internal/lsp/` | Message copy between a client and the server |
| `internal/server/` | Choice, start, shared use, and idle stop of a server, and the cleanup |
| `internal/root/` | Gradle root of a folder, and the same root in the main checkout |
| `internal/lockfile/`, `internal/atomicfile/` | File locks and complete file writes between processes |
| `internal/environment/` | Environment variables of the server and of Gradle |
| `internal/seed/` | Copy of the main caches for a new worktree |
| `internal/sources/` | Gradle run before the first start of a root |
| `internal/reimport/` | Import after a failed import |
| `internal/variant/`, `internal/warmup/`, `internal/scriptmodel/`, `internal/download/`, `internal/properties/` | One subcommand or one file each |
| `internal/rclass/` | `R.java` files from Android resources |
| `internal/realserver/` | Test with the real kotlin-lsp server |
| `gradle/` | Init script and Tooling API client, embedded in the binary |
| `bench/` | `scale.py` makes a larger copy of nowinandroid, and `bench.py` measures the binary in it. The usage is at the start of each file. |
| `integrations/neovim/` | Neovim plugin and its tests |
| `integrations/claude-code/`, `integrations/.claude-plugin/` | Claude Code plugin and marketplace |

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
