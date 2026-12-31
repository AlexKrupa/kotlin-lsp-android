# Claude Code integration

A Claude Code plugin that starts `kotlin-lsp` for `.kt` and `.kts` files, with the same entry as the
official `kotlin-lsp` plugin. To install it, see the [README](../../README.md#claude-code).

## Update

Claude Code runs a copy of the plugin. After a change of the plugin, run:

```sh
claude plugin update kotlin-lsp-android@kotlin-lsp-android
```

## Agent instructions

Without a rule, agents often use grep for Kotlin symbols. Add this rule to the instructions of
each Gradle project, for example `CLAUDE.local.md`. The rule works best there. In the global
instructions, agents follow it less often.

```md
## Kotlin navigation

Before you rename, change, or remove a Kotlin declaration that is used in several files, or whose
name other declarations also have, get its uses with one `LSP` `findReferences` call. To add a
function to an interface, use `goToImplementation`. For everything else, grep is fine.

- Load it first: `ToolSearch` with `select:LSP`.
- `line` and `character` must point at the first letter of the name in its declaration. Get them
  from `rg -n --column '<name>' <file>`.
- The first result can be incomplete. If it has only the declaration or fewer files than you
  expect, wait 10 s and call it again.
- The result has the file and line of each use. Do not search for the name again. Print only these
  lines, change them with one script, and compile.
- The results do not include code of other build variants, such as `src/prod`. Search there with
  grep.
```
