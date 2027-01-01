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
- The result has the file and line of each use. Do not search for the name again. Print only these
  lines, change them with one script, and compile.
- The results do not include code of other build variants, such as `src/prod`. Search there with
  grep.
```

### Evals

Limited evals in Claude Code: 17 coding tasks and 4 questions about the code. The prompts did not
mention the LSP. Most ran on [nowinandroid](https://github.com/android/nowinandroid), enlarged about
10 times by a script, with many repeated names to make grep harder. 3 ran on the original.

Coding tasks, compared with no LSP on the same tasks. Time does not include Gradle:

| Model | Rule | Tasks | Passed | Cost | Time |
| --- | --- | --- | --- | --- | --- |
| Opus 5.6 | No LSP | 17 | 69/69 | baseline | baseline |
| Opus 5.6 | This rule | 12 | 62/62 | -23% | -11% |
| Opus 5.6 | LSP only for ambiguous names | 14 | 44/44 | -13% | -11% |
| Opus 5.6 | LSP for everything | 14 | 60/60 | +2% | +6% |
| Sonnet 5.6 | No LSP | 10 | 44/46 | baseline | baseline |
| Sonnet 5.6 | This rule | 4 | 32/32 | -17% | -4% |
| Sonnet 5.6 | LSP only for ambiguous names | 6 | 14/14 | -8% | +7% |
| Sonnet 5.6 | LSP for everything | 10 | 46/46 | -5% | +6% |

- Differences under about 10% can be chance.
- This rule was tuned on 4 of the Opus tasks. On the other 8: -18% cost, -3% time.
- Savings were similar for renames, parameter changes, and new interface functions. A rename in only
  2 files cost more.
- Both failed runs missed files in a rename.
- Without a rule, agents did not use the LSP.
- Questions: no clear difference. Tested only with Opus and the other two rules.
