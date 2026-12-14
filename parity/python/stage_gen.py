"""Write parity/stage/expected/: the pinned Python SDK's `voqalize stage` output
for every spec in parity/stage/specs/ (the gen fixture set, gate 4).

    parity/.venv/bin/python -I parity/python/stage_gen.py           # writes the files
    parity/.venv/bin/python -I parity/python/stage_gen.py --check   # exit 1 if stale

Run from the repository root: the paths below are relative to it, and they are
written into the outputs (the TypeScript header names the spec and the
command), so the Go side runs its CLI with the same relative paths.

For each spec <name>.json it runs Python's own CLI (voqalize.sdk.cli.main) and
writes:

- <name>.ts, <name>.json, <name>.prompt: what
  `voqalize stage gen parity/stage/specs/<name>.json --ts ... --json ... --prompt ...`
  writes (TypeScript, the page's JSON, the cue lines);
- <name>.check: what `voqalize stage check <spec>` prints on stdout;
- <name>.cli: each command run, its exit code and its stderr: that gen,
  `stage check`, `stage check --strict`, and `types --scene <spec> -o /dev/null`
  (whose file is Python, so only its message and exit code are compared);
- <name>.tree.json: spec.model_dump(mode="json", by_alias=True,
  exclude_defaults=True), json.dumps(indent=2, ensure_ascii=False): the seam
  StageSpec.tree() is held to;
- <name>.canonical.json: spec.canonical(), the text hashed.

and, for the whole set: all.check and all.cli (one `stage check` over every
spec, in name order) and stage.schema.json (`voqalize stage schema -o`).
"""

from __future__ import annotations

import argparse
import contextlib
import io
import json
import os
import shlex
import sys
from pathlib import Path

# Hermetic: clear VOQAL_*/VOQALIZE_* before the SDK is imported.
for _var in [v for v in os.environ if v.startswith("VOQAL")]:
    del os.environ[_var]
os.environ["COLUMNS"] = "80"

from voqalize.sdk.cli import main  # noqa: E402
from voqalize.sdk.stage import load_spec  # noqa: E402

SPECS = Path("parity/stage/specs")
OUT = Path("parity/stage/expected")


def run(argv: list[str]) -> tuple[int, str, str]:
    """Python's CLI on argv: exit code, stdout, stderr (a SystemExit message
    goes to stderr, exit 1, as the interpreter prints it)."""
    out, err = io.StringIO(), io.StringIO()
    with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
        try:
            code = main(argv)
        except SystemExit as e:
            if isinstance(e.code, str):
                print(e.code, file=sys.stderr)
                code = 1
            else:
                code = int(e.code or 0)
    return code, out.getvalue(), err.getvalue()


def log(argv: list[str], code: int, err: str) -> str:
    return f"$ voqalize {shlex.join(argv)}\n[exit {code}]\n{err}"


def generate(out: Path) -> dict[str, bytes]:
    """Every expected file, by name, written under out (the paths the
    commands name are always under OUT)."""
    files: dict[str, bytes] = {}
    specs = sorted(SPECS.glob("*.json"))
    for spec_path in specs:
        name = spec_path.stem
        src = spec_path.as_posix()
        dest = {ext: (OUT / f"{name}.{ext}").as_posix() for ext in ("ts", "json", "prompt")}
        cli = []
        gen = ["stage", "gen", src, "--ts", dest["ts"], "--json", dest["json"], "--prompt", dest["prompt"]]
        code, _, err = run(gen)
        if code != 0:
            raise SystemExit(f"{src}: stage gen failed\n{err}")
        cli.append(log(gen, code, err))
        for ext in ("ts", "json", "prompt"):
            files[f"{name}.{ext}"] = Path(dest[ext]).read_bytes()
        check = ["stage", "check", src]
        code, stdout, err = run(check)
        files[f"{name}.check"] = stdout.encode()
        cli.append(log(check, code, err))
        strict = ["stage", "check", "--strict", src]
        code, _, err = run(strict)
        cli.append(log(strict, code, err))
        scene = ["types", "--scene", src, "-o", os.devnull]
        code, _, err = run(scene)
        cli.append(log(scene, code, err))
        files[f"{name}.cli"] = "".join(cli).encode()
        spec = load_spec(spec_path)
        tree = spec.model_dump(mode="json", by_alias=True, exclude_defaults=True)
        files[f"{name}.tree.json"] = (json.dumps(tree, indent=2, ensure_ascii=False) + "\n").encode()
        files[f"{name}.canonical.json"] = (spec.canonical() + "\n").encode()
    every = ["stage", "check", *(p.as_posix() for p in specs)]
    code, stdout, err = run(every)
    files["all.check"] = stdout.encode()
    files["all.cli"] = log(every, code, err).encode()
    schema = ["stage", "schema", "-o", (OUT / "stage.schema.json").as_posix()]
    code, _, err = run(schema)
    if code != 0:
        raise SystemExit(f"stage schema failed\n{err}")
    files["stage.schema.json"] = (OUT / "stage.schema.json").read_bytes()
    files["stage.schema.cli"] = log(schema, code, err).encode()
    return files


def main_() -> None:
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--check", action="store_true", help="exit 1 if a committed file differs")
    args = ap.parse_args()
    before = {p.name: p.read_bytes() for p in OUT.glob("*")} if OUT.is_dir() else {}
    OUT.mkdir(parents=True, exist_ok=True)
    files = generate(OUT)
    stale = sorted(n for n in set(files) | set(before) if files.get(n) != before.get(n))
    if args.check:
        # Put back what was there: --check writes nothing.
        for name in files:
            if name in before:
                (OUT / name).write_bytes(before[name])
            else:
                (OUT / name).unlink(missing_ok=True)
        if stale:
            print(f"stale: {', '.join(stale)}", file=sys.stderr)
            raise SystemExit(1)
        return
    for name, data in files.items():
        (OUT / name).write_bytes(data)
    for name in set(before) - set(files):
        (OUT / name).unlink()
    print(f"wrote {OUT} ({len(files)} files, {len(stale)} changed)", file=sys.stderr)


if __name__ == "__main__":
    main_()
