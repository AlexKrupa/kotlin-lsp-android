# Claude Code integration

A Claude Code plugin that starts `kotlin-lsp` for `.kt` and `.kts` files, with the same entry as the
official `kotlin-lsp` plugin. The [README](../../README.md#claude-code) has the install steps.

## Update

Claude Code runs a copy of the plugin. After a change of the plugin, run:

```sh
claude plugin update kotlin-lsp-android@kotlin-lsp-android
```

## Agent instructions

Without a rule, agents often use grep for Kotlin symbols. Add this rule to the instructions of
each Gradle project, for example `CLAUDE.local.md`. The rule works best there. In the global
instructions, agents follow it less often.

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
