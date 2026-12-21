# cmd/voqalize/

The `voqalize` CLI. Python has two entry points, the `voqalize` console script and `python -m
voqalize.conformance`; Go has one binary.

| File | Commands | Python |
|---|---|---|
| `main.go` | root help, `voqalize conformance` | `voqalize.sdk.cli`, `voqalize.conformance.__main__` |
| `types.go` | `voqalize types <package>` (TypeScript via `internal/tsgen`) | `voqalize types <module>` |
| `stage.go` | `voqalize stage gen\|check` | `voqalize stage gen\|check` |
| `stage_schema.go` | `voqalize stage schema` | `voqalize stage schema` |

- **The bench reads flags without running the code** (`parity/cmd/gosurface`). Declare every flag as `fs.<Type>Var(&v, "name", <literal default>, "usage")` or `fs.<Type>(...)` on a `flag.NewFlagSet("voqalize <sub>", …)`. Declare positionals with a `//parity:positional <name> <nargs> <help>` comment directly above the `NewFlagSet` line. The report checks names, types and defaults against Python's argparse.
- **Usage errors, help text and exit codes copy argparse's:** exit 2 for usage, the `voqalize: error: …` lines, unique-prefix matching, and `-h` handling. Tests compare them against Python's CLI when `PARITY_PYTHON` is set.
- **Go writes a one-line error where Python crashes with a traceback.** The exit code is the same.
