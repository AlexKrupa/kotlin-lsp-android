# Limits

## Variants and resources

- You can request one variant name for the whole build, not a different variant for a single module.
- An import configures only the variants that the LSP uses. Build logic that needs another variant, for
  example a task by its name, can fail the import. Set
  [`all-variants=true`](config.md#root-properties) to configure all variants.
- If the build has other build types, flavors, or variants in an IDE import than in a Gradle run from the
  terminal, each import starts one more Gradle run.
- A new resource that a Gradle plugin generates shows only after a build.
- With `android.nonTransitiveRClass=false`, the `R` names from dependencies are errors in the editor.

## Gradle scripts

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

## Java files of libraries

- In the Java files of libraries and of the Android SDK, kotlin-lsp gives no definition. The Neovim
  plugin finds the declaration with the hover of kotlin-lsp and a text search. In a measurement with
  1400 uses, the jump went to the exact declaration for 99% of the uses in library jars and for 91%
  in the SDK.
- In the SDK, the hover is empty for hidden APIs. For a hidden member of another class, or a member
  that is inherited from one, the jump is a name lookup. It can give several declarations or a wrong
  one.
- If a new kotlin-lsp version changes the format of the hover, the search goes through the enclosing
  scopes of the file, and then the name lookup.
- Neovim does not respond during the text search. The first jump to a type in the SDK takes
  about 0.3 s, because it reads the package of each source file. A next jump usually takes less than
  0.1 s.

## Searches of the whole project

- The references, rename, implementations, workspace symbols, incoming calls, and subtypes wait until
  the index has the latest file changes. The first search after a connect also waits for the import.
  In the 10 times larger nowinandroid of `bench/scale.py`, this takes about 30 s, or 55 s if two
  worktrees import at the same time. A later search waits less than 0.1 s. For details, see
  [Wait for the index](architecture.md#wait-for-the-index).
- If the index is not ready after 60 s, the search returns an error. Try it again later.
- In the first seconds after a connect, a lookup of a name in a `.gradle.kts` file can block Neovim for
  10 s and find nothing.

## Environment of the server

- Without a `java-home` key, two clients of one worktree can have a different `JAVA_HOME`, for example
  Neovim and Claude Code. Each connection with another `JAVA_HOME` than the last one then starts a
  full import. Set `java-home` to prevent this.
- The server and its imports have the environment variables of the client that started the server, for
  example `ANDROID_HOME` or `ORG_GRADLE_PROJECT_*`. Only `JAVA_HOME` is separate for each worktree. If
  another worktree needs other values, set `shared-server=false` in it.

## Imports and file events

- After a change of the time of a build script, kotlin-lsp starts a full import, also with the same
  content. Examples are `sed -i` on all files or a `git checkout`. After an automatic import, the
  next burst of file writes, for example a mass edit, can start one more import. The binary cannot
  change this. For details, see [Automatic imports](architecture.md#automatic-imports).
- macOS allows 1024 file event (FSEvents) clients for the whole system. If all are in use, the
  server cannot watch files and answers no request. Then the client shows the error
  `the server cannot watch files`, and the binary stops the server. A common cause is many
  `git fsmonitor--daemon` processes. `pgrep -fl fsmonitor--daemon` lists them.
