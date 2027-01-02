# Architecture

Each LSP client starts its own `kotlin-lsp` proxy. The proxies of all worktrees of a git repo share one
kotlin-lsp server. The server stays after the last client exits, until the idle stop.

## Processes

```mermaid
flowchart LR
    neovim[Neovim plugin] -- stdio --> proxy[Proxy, one for each client]
    other[Other LSP client] -- stdio --> proxy
    proxy -- TCP --> server[kotlin-lsp server, one for each git repo]
    proxy -- first start --> gradle[Gradle run with the init script]
    proxy -- first start of a new worktree --> seed[Copy of the main cache folder]
    server -- import --> gradle
    proxy -- starts --> watch[Watch process, one for each server]
    watch -- idle stop --> server
    gradle -- writes --> cache[(Cache folder of the worktree)]
    cache -- workspace.json --> server
    neovim -- script-model --> cache
```

| Process | Work |
| --- | --- |
| Proxy | Finds the root and copies the LSP messages. It adds the projects to `initialize` and sets `rootPath`, `rootUri`, and `workspaceFolders` to the root, so that all clients of the root share one index folder. It also adds the settings of the root to `initialize`: the cache folder, the variant, a hash of the variant selection, `all-variants`, and the JDK. It saves the result of each import that the server reports, and shows the problems of the last import once. After an import, it gives the new libraries to the server, see [New libraries](#new-libraries). If the import found an old variant selection, it selects the variants again, see [Variant selection](#variant-selection). It replaces locations in `R.java` with the XML. It holds searches of the whole project until the index is ready, see [Wait for the index](#wait-for-the-index). At the `initialize` response, it saves the index folder and reads `server.log` for a file watcher failure. After a failure, it stops the server and sends the error to the client. If no server runs, it starts one. The Gradle run of a worktree is before this start, so the clients of other worktrees do not wait for it. After a failed import, it starts the next import. |
| kotlin-lsp server | Analyzes the Kotlin code. It opens the workspace of a worktree at its first client and closes it, with its index, after the last one. Its environment is from the client that started it, without the cache folder, the variant, and the JDK of the root. It reads the library sources from `workspace.json`. It runs with `MallocLargeCache=0`, so that macOS does not keep the large memory blocks that the server frees. |
| Seed | At the first start of a new linked worktree, copies the cache folder of the main worktree and replaces its paths. The index comes from the main worktree too, see [Index of a new worktree](#index-of-a-new-worktree). |
| `variant set` | Saves the variant and starts the separate Gradle run. If the server in `<key>/server` still runs, it then connects a short client with the new variant. kotlin-lsp starts an import when the settings in `initialize` change, and all clients of the root get its result. The short client compares its settings with `<key>/settings`. If they are different, it waits for the end of the import and of its indexing. With no such server, no client starts. |
| Gradle run | Runs the init script `gradle/lsp-library-sources.gradle`: before the first client of a worktree connects, at `variant set`, after an import that found an [old selection](#old-selection), and in each server import. The separate run holds the lock of the root and uses its own copy of the script. It selects the variant of each Android module, and writes the library sources, the variants, the list of the resource folders, and the `R` classes of the libraries. In the server import, it gives each Android module a `compileKotlin` task with the Kotlin compiler options of the selected variant, and makes kotlin-lsp also read the dynamic feature and test modules. |
| Watch process | Stops the server after the `idle-stop` time with no client, 1 hour by default. Stops it within a minute if no client is connected and none of its worktrees exists. Writes the init script again when a kernel event (`kqueue`) reports a change of the server folder, because kotlin-lsp deletes the script after each import. Updates `R.java` after a change of a resource or of `modules.json`. Removes old caches, see [Removal of old caches](#removal-of-old-caches). |
| Neovim plugin | Starts the client again after the server closes the connection, opens `jar:` buffers, moves library locations to sources, finds definitions in the Java files of libraries with the hover of the server and a text search, and does the name lookup in `.gradle.kts` files. The name lookup uses the Gradle script model, which the plugin writes with `kotlin-lsp script-model` after each import. |
| Claude Code plugin | Starts the proxy for `.kt` and `.kts` files. |

## Cache folder

The cache root is `$KOTLIN_LSP_CACHE`. The default is `~/.cache/kotlin-lsp`. Each Gradle root has
the folder `<cache root>/<key>/`, and each server has the folder `<cache root>/servers/<key>/`. The
key is the first 12 hex characters of the `sha256` of a path: the root path, or for a shared server the
git common folder.

| File | Content |
| --- | --- |
| `servers/<key>/server.log` | Log of the server. Each server start empties it. The Gradle import logs only warnings and errors, because its INFO lines grow the log by hundreds of MB per hour. |
| `servers/<key>/port`, `servers/<key>/pid` | The port and the process ID of the server |
| `servers/<key>/idle-stop` | The `idle-stop` time of the worktree that started the server |
| `servers/<key>/lsp-library-sources.gradle` | The init script of the server imports. kotlin-lsp deletes it after each import. |
| `servers/<key>/lock` | A client holds this lock while it connects to the server or starts it |
| `servers/<key>/clients` | Each connected client of the server holds this lock shared |
| `servers/<key>/joined` | Tells the watch process that a client joined |
| `servers/<key>/watcher-checked` | The size of `server.log` that the check for the file watcher failure read |
| `servers/<key>/watch.log` | Log of the watch process |
| `servers/<key>/watch.lock` | The watch process holds this lock. The file has its process ID, for `kotlin-lsp restart`. |
| `<key>/lock` | The lock of the root. `variant set` holds it until its Gradle run ends and its short client is connected, each other client until it is connected. Thus a client never starts with a variant whose `R` classes do not exist yet. |
| `<key>/clients` | Each connected client of the root holds this lock shared |
| `<key>/root` | The root path, for the cleanup |
| `<key>/server` | The key and the process ID of the server that the last client connected to |
| `<key>/copy-server` | The key and the process ID of the last server that opened the index only to copy it for another worktree |
| `<key>/settings` | The settings of the last client, which it sends in `initialize`: the cache folder, the variant, a hash of the variant selection, `all-variants`, and the JDK |
| `<key>/index` | The index folder of kotlin-lsp for the root |
| `<key>/import` | The result of the last Gradle import of the server: `succeeded`, `failed`, or `without-script` if the init script did not complete. kotlin-lsp reports the end of an import only to the client of the root that is connected for the longest time. This client writes the file. `variant set` waits for it, and the other clients read it. |
| `<key>/lsp-library-sources.gradle` | The init script of the separate Gradle run |
| `<key>/variant` | The variant that `variant set` saved |
| `<key>/variants.json` | The variants of each module, and the selected one |
| `<key>/variant-selection.json` | The variants that the import keeps in each module. See [Variant selection](#variant-selection). |
| `<key>/variant-selection-old` | Exists if an import found that the selection is old. It has the reasons. |
| `<key>/library-sources/workspace.json` | The libraries with their sources, for the server |
| `<key>/library-sources/workspace-next.json` | The libraries of the last server import, if they are different from `workspace.json`. See [New libraries](#new-libraries). |
| `<key>/library-sources/gradle-scripts.json` | The Gradle script model |
| `<key>/library-sources/modules.json` | The resource folders of each Android module, for the selected variant |
| `<key>/library-sources/r-classes/` | A jar with the `R` classes of all libraries |
| `<key>/r-src/<module>/` | `R.java` of the module and of its `androidTest`, for the server |
| `<key>/r-src.lock` | Held during a write of `R.java` |
| `<key>/download-started` | Has the time of `missing-sources.json` at the last start of the download. A newer list starts the download again. |
| `<key>/last-import` | The time of the last import. The script model runs only after a new import. |
| `<key>/problems.json` | The internal APIs that did not work in the last Gradle run, with the lost feature, the version, and the error |
| `download.log` | Log of the background downloads of the Android SDK and Gradle sources |
| `starts.lock` | Each client holds it shared until it saved its index folder. The removal of unused folders holds it exclusive. |

### Choice of the server

A client takes the lock of its root and then picks the server:

1. The server in `<key>/server` or in `<key>/copy-server`, if it still runs with the same process ID.
   Two servers then never open the same index. Thus a change of `shared-server` waits until the old
   server stops.
2. With `shared-server=false`, the own server of the root.
3. Else the server of the git common folder (`git rev-parse --git-common-dir`). A submodule has its own
   git common folder. A root outside git has its own server.

If the process of the picked server runs but does not listen, for example during its stop, the client
stops it and waits for its end. Then it starts the new server.

### Index

kotlin-lsp keeps its index outside the cache root, in
`~/Library/Caches/JetBrains/IntelliJServer/workspaces/<index key>/index/kotlin-server/rocks/`. It
is a RocksDB database with the index and the workspace model. The index key has no known formula.
It depends on the exact text of `rootPath`, `rootUri`, and the `workspaceFolders` URIs of
`initialize`. A different text, for example a `/` at the end of `rootUri`, gives a new index
folder, which kotlin-lsp builds from the start. The `initialize` response has the folder in
`capabilities.experimental.indexDir`, with the suffix `/index/kotlin-server`.

kotlin-lsp never answers `initialize` if another process has the index of the root open.

### Wait for the index

After the first client of a worktree connects, kotlin-lsp 271.6135.0 answers requests from its saved
index before it compares the index with the files. For files that changed with no connected client, a
search of the whole project then gives old results, with no error. The same can occur for a short time
after a file change in a running session.

The proxy works around this in `internal/proxy/staleindex.go`. It holds each search and first sends
the server command `wait-for-highwatermark`. The server answers when all earlier file changes are in the
index. Then the proxy sends the search. All other messages pass at once.

| Event during the wait | Result |
| --- | --- |
| No answer after 60 s | The client gets the error `RequestFailed` |
| The client cancels the search | The client gets the error `RequestCancelled` |
| The document of the search changes or opens again | The client gets the error `ContentModified`, because the position can now point to another symbol |
| The command fails | The proxy sends the search |

If the server does not list the command in its `initialize` response, the proxy holds no search.

### Index of a new worktree

A linked worktree with no index gets the index of the main worktree in one of two ways:

- **Shared server:** the proxy adds `fromWorkspace`, the URI of the main root, to
  `initializationOptions`. The server then copies the main index itself. It keeps the main index open
  until the last client of the new worktree disconnects. Thus the proxy adds the key only if the main
  worktree uses the same server, and saves the server in `copy-server` of the main worktree. Else the new worktree builds a new index.
- **Own server:** the proxy starts the server once to get the index folder of the root, stops it, and
  fills the folder with an APFS clone of the main index. If the server then exits before it listens,
  the proxy deletes the clone and starts the server again.

### Removal of old caches

The watch process removes caches at these times:

- At its start and its end: the cache folder and the index of each root that no longer exists, and the
  server folders with no root.
- At its start: each folder of `workspaces` that no cache folder has in its `index` file. It waits up
  to 30 seconds in two cases, then skips this step: a client holds `starts.lock`, or a running server
  opened a root that has no `index` file. If `KOTLIN_LSP_CACHE` is set, it always skips
  this step.
- While the server runs: the cache folder and the index of a deleted worktree, for example after
  `git worktree remove`. This is at the second check in a row with no client of the worktree, so within
  two minutes after its last client exits. The checks are 1 minute apart, because the server closes
  the index files a moment after the disconnect. The server keeps running for the other worktrees.

### Older cache folders

An older version of the binary kept the files of the server in `<key>/`. The file `<key>/server.log`
marks such a folder. The next client stops the old server and saves the index folder from the log.
Then it deletes the old files.

A cache folder with no `root` file is from a much older version and stays. If its server does not run,
you can delete it by hand.

## Variant selection

The LSP uses one variant of each Android module. The separate Gradle run configures all variants and
selects from them. The server import turns off all variants that the selection does not need, so it
takes less time.

| Module | Variant |
| --- | --- |
| App | The variant of `variant set`, if the app has it. Else the default variant of AGP: the build type with `isDefault`, the most flavors with `isDefault`, the build type `testBuildType` or `debug`, then the names in alphabetical order. |
| Module that an app or its tests need | The variant that Gradle resolves for the app |
| Dynamic feature or test module | The variant with the name of the app variant. Else the variant of `variant set`, or its own default. |
| Other library | The variant of `variant set`, or its own default. The modules that it needs get the variants that Gradle resolves. |

- If modules need different variants of one library, the import configures all of them. The LSP uses the
  one that the first app needs.
- A test module can test an app variant that the LSP does not use, for example `:benchmarks` of
  nowinandroid. The import does not keep that app variant, because it needs one more variant of each
  library.
- A dependency on a configuration that the build added, for example
  `project(path = ":lib", configuration = "testArtifacts")`, does not tell which variant it needs. The
  import then keeps all variants of that module.
- The run resolves the project dependencies with an internal API of Gradle. If the API does not work,
  the import keeps all variants, and the editor shows an error.

### Old selection

The import compares the modules with the saved selection. The selection is old in these cases:

- An Android module is new, or its build types, flavors, or defaults changed.
- The build turned off a variant that the selection keeps.
- A project dependency does not resolve, and it did resolve in the separate run.

The import then configures all variants of the new and changed modules, and writes
`variant-selection-old`. A module whose kept variant the build turned off has no variant in this import.
A new `runtimeOnly` dependency does not make the selection old, because the import resolves only the
compile classpaths.

After the import and its indexing, the proxy starts the separate run again. If
the selection is different, a short client starts one more import, as for `variant set`.

The first client of a worktree also starts the separate run if the selection is old or missing. Each
client starts it if `all-variants` changed.

## Kotlin compiler options

kotlin-lsp reads the Kotlin compiler options of a module, for example the opt-ins, only from the
Gradle task `compileKotlin`. An Android module has no task with this name. Thus the init script
gives each Android module a `compileKotlin` task with the options of the `compile<Variant>Kotlin`
task of the selected variant. The server then knows the opt-ins of `optIn` and of `-opt-in` in
`freeCompilerArgs`.

## Automatic imports

kotlin-lsp runs a full import when the first client of a worktree connects, also when it loads the
workspace model from its cache.

kotlin-lsp has two import targets for each root: the Gradle root and the `json` project in
`library-sources`. It watches the build scripts of each target and imports a target again after a
change. The binary cannot change this behavior. The facts below are for kotlin-lsp 271.6135.0.

| Target | Build scripts |
| --- | --- |
| Gradle | `settings.gradle(.kts)`, `gradle.properties`, `gradlew`, `gradle/wrapper/gradle-wrapper.properties`, `gradle/*.versions.toml`, and the `build.gradle(.kts)` and `gradle.properties` of each project |
| `json` | `workspace.json` only |

- The server compares the modification time and the size of a build script, not its content. A
  `touch` of `app/build.gradle.kts` starts a full Gradle import.
- An event starts the import of its target after 500 ms with no new event. The time is fixed in the
  server. No `initialize` option or system property changes it or turns off the imports.
- The other files in `library-sources` never start an import.
- A change of `workspace.json` during an import cancels the import. Then the server starts an import of
  both targets, so Gradle runs from the start.
- After an import that succeeded, a change of `workspace.json` starts an import of only the `json`
  target. For the 10 times larger nowinandroid of `bench/scale.py`, it takes about 4 s. After a failed
  import, it starts an import of both targets.

### New libraries

The init script must not change `workspace.json` during a server import. Thus it writes
`workspace-next.json` if the libraries changed. The client that gets the messages about the import moves
this file to `workspace.json` when these conditions are true:

- The import succeeded.
- The server had no active progress report for 1 second, so the indexing has ended.
- No other import started.

`kotlin-lsp warmup` does not wait 1 second: it moves the file when the server reports that it is ready.

The server then imports the `json` target. If no client moved the file, the next first client of the
worktree moves it before it connects. A new worktree gets the libraries of the newer file.

The separate Gradle run writes `workspace.json` directly and deletes `workspace-next.json`. If the
libraries changed, this cancels a running import of the server.

### Rescans

The facts in this section are for kotlin-lsp 271.3588.0.

A rescan follows an overflow of the native file watcher, for example after a burst of file writes in
the root. The server logs `The file watcher lost changes under the <type> target`. At a rescan, a
build script counts as changed in two cases:

- Its time or size is different from the end of the last import of its target.
- Its time is later than 2 s before the start of that import.

The results:

| Case | Effect at the next rescan |
| --- | --- |
| An edit of a build script started an automatic import 0.5 s later, so the time of the script is inside the 2 s. | One more full Gradle import. If the rescan comes during an import, one more import follows it. |
| A `json` and a Gradle request come in the same 500 ms. | One import of both targets. The `json` part adds no time. |

## Measurements

In [nowinandroid](https://github.com/android/nowinandroid). The first row is for kotlin-lsp
271.4960.0, the median of 10 runs. The other rows with no version are for kotlin-lsp 271.3588.0. Each
time starts at the start of the client. In all runs of this section, each worktree had its own server.

| Step | Time or size |
| --- | --- |
| New server start with warm caches, until `intellij/ready-for-test` | about 19 s, 32 s with 271.3588.0 |
| Memory of a server (`footprint`) with one client and one open file, 271.6135.0, median of 3 runs | 1.9 GB, peak 3.0 GB. Without `MallocLargeCache=0`: 3.4 GB, peak 4.3 GB |
| First definition result, with a warm-up | 2.9 s |
| First definition result, without a warm-up | 4.6 s |
| Warm-up of a new worktree with a copy of the main caches | 13 s |
| `script-model`, with a running Gradle daemon | about 1 s |

kotlin-lsp 271.3588.0 sends `intellij/ready-for-test` only after the diagnostics are ready. With
kotlin-lsp 271.2085.0, the same new server start sent it after 8 s. The definition times of the two
versions are the same.

A new linked worktree of nowinandroid, and the definition of a project function (`NiaButton`):

| Run | `initialize` | First correct definition | `intellij/ready-for-test` |
| --- | --- | --- | --- |
| Main worktree, warm cache | 2.8 s | 4.6 s | 32.5 s |
| New worktree, no copy | 6.0 s | 6.6 s | 48.6 s |
| New worktree, copy of the main caches | 3.2 s | 3.8 s | 41.1 s |
