# Config

## Root properties

To configure a root, put the optional file `.kotlin-lsp.properties` in it. Each line is
`key=value`. A line that starts with `#` is a comment.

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
| `all-variants` | `true`: each import configures all variants of all Android modules, and takes more time. The LSP selects the requested variant in each module that has it, or else the shortest name, with `debug` first. It ignores the defaults of the build. `false`: see [Variant selection](architecture.md#variant-selection). Use `true` if the build fails because a variant is turned off. | `false` |

A change of `shared-server`, `heap`, or `idle-stop` applies after `kotlin-lsp restart` or the idle
stop of the server. A change of `java-home` or `all-variants` applies at the next start of a
client, and starts an import. If the file has an unknown key or an invalid value, the client does not start and shows the
error.

A linked worktree also reads the file of the same Gradle root in the main checkout. If both files have
a key, the value in the file of the linked worktree applies. A worktree of a bare repo and a submodule
read only their own file.

## Environment variables

| Variable | Value | Default |
| --- | --- | --- |
| `KOTLIN_LSP_SERVER` | Path of the kotlin-lsp server | `/opt/homebrew/bin/kotlin-lsp` |
| `KOTLIN_LSP_CACHE` | The cache root, see [Cache folder](architecture.md#cache-folder) | `~/.cache/kotlin-lsp` |
