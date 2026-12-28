# Neovim integration

A Neovim plugin for the `kotlin_lsp` client. It opens library sources, looks up names in
`.gradle.kts` files, and selects the build variant. The [README](../../README.md#neovim) has the
install steps.

## Requirements

The plugin needs these in addition to the [main requirements](../../README.md#requirements):

- Neovim 0.11 or later, with `zip`, `unzip`, and `rg` on PATH.
- Java 17 or later, for the model of the `.gradle.kts` files: the JDK of the `java-home` key or of
  `JAVA_HOME`, or else `java` on PATH.

## Build variants

`:AndroidVariant` shows a picker with the build variants, and `:AndroidVariant <name>` sets one.
[Usage](../../docs/usage.md#variants) has the details.
