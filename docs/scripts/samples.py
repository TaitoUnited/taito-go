#!/usr/bin/env python3
"""Regenerates the terminal samples in docs/src/samples/.

Runs the commands below with the taito binary of this checkout (make build)
in a copy of scripts/sample-project, with colours forced, and saves what they
print. Paths of this computer are replaced by neutral ones, and the columns of
tables are padded again after that.

Usage: python3 docs/scripts/samples.py
"""

import os
import pathlib
import re
import shutil
import subprocess
import tempfile

DOCS = pathlib.Path(__file__).resolve().parent.parent
REPO = DOCS.parent
TAITO = REPO / "bin" / "taito-go"
OUT = DOCS / "src" / "samples"

# Sample name, arguments, and whether a failure is expected.
SAMPLES = [
    ("doctor", ["doctor"]),
    ("plan", ["compose", "start", "--plan", "--detach"]),
    ("help", ["database", "--help"]),
    ("version", ["version"]),
    ("links", ["links"]),
    ("task-list", ["task", "list"]),
    ("validate", ["config", "validate"]),
    ("error", ["links", "--env", "pr-123"]),
]

ANSI = re.compile(r"\x1b\[[0-9;]*m")


def width(text):
    return len(ANSI.sub("", text))


DIM, RESET = "\x1b[2m", "\x1b[m"


def repad(lines):
    """Draws each bordered table again, with columns as wide as their cells."""
    result, table = [], []

    def cells(line):
        parts = line.split("│")[1:-1]
        parts = [re.sub(r"^\x1b\[m", "", part) for part in parts]
        return [re.sub(r"\x1b\[2m\s*$", "", part).strip() for part in parts]

    def flush():
        if not table:
            return
        rows = [cells(line) for line in table if "│" in line]
        widths = [max(width(row[i]) for row in rows) for i in range(len(rows[0]))]
        bar = DIM + "│" + RESET
        for line in table:
            plain = ANSI.sub("", line)
            if "│" in plain:
                row = cells(line)
                result.append(bar + "".join(" " + c + " " * (widths[i] - width(c)) + " " + bar for i, c in enumerate(row)))
            else:
                mid = {"╭": "┬", "├": "┼", "╰": "┴"}[plain[0]]
                result.append(DIM + plain[0] + mid.join("─" * (w + 2) for w in widths) + plain[-1] + RESET)
        table.clear()

    for line in lines:
        plain = ANSI.sub("", line)
        if plain and (plain[0] in "╭│" or plain[0] in "├╰" and " " not in plain):
            table.append(line)
        else:
            flush()
            result.append(line)
    flush()
    return result


def main():
    OUT.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory() as work:
        work = pathlib.Path(work).resolve()
        project = work / "shop"
        shutil.copytree(DOCS / "scripts" / "sample-project", project)
        home = work / "home"
        home.mkdir()
        env = dict(os.environ, HOME=str(home), CLICOLOR_FORCE="1", LC_ALL="C.UTF-8")
        env.pop("NO_COLOR", None)
        for name, args in SAMPLES:
            run = subprocess.run([str(TAITO), *args], cwd=project, env=env, capture_output=True, text=True)
            text = run.stdout + run.stderr
            text = text.replace(str(project), "/home/me/shop").replace(str(REPO / "legacy"), "/usr/local/lib/taito")
            directories = sorted({d.rstrip("/") for d in os.environ.get("PATH", "").split(os.pathsep) if d.startswith("/")}, key=len, reverse=True)
            text = re.sub("(?:" + "|".join(map(re.escape, directories)) + ")/", "/usr/local/bin/", text)
            text = re.sub(r"\b[0-9a-f]{40}\b", "0000000", text)
            text = re.sub(r"darwin/arm64|linux/amd64|linux/arm64", "linux/amd64", text)
            lines = repad(text.strip("\n").split("\n"))
            (OUT / f"{name}.ansi").write_text("$ taito-go " + " ".join(args) + "\n" + "\n".join(lines) + "\n")
            print(f"{name}.ansi")


if __name__ == "__main__":
    main()
