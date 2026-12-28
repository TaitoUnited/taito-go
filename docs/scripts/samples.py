#!/usr/bin/env python3
"""Regenerates the terminal samples in docs/src/samples/.

Runs the commands below with the taito binary of this checkout (make build)
in a copy of scripts/sample-project, with colours forced, and saves what they
print. Paths of this computer are replaced by neutral ones, and the columns of
tables are padded again after that.

The promote samples run in a Git repository that is made here, with a
remote in a directory next to it. Their questions are answered through a
pseudo-terminal, as a person would.

Usage: python3 docs/scripts/samples.py
"""

import os
import pathlib
import pty
import re
import select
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

# The taito.yaml of the promote samples.
PROMOTE_CONFIG = """version: 1
name: shop
links:
  app:
    url: http://localhost:8080
environments:
  dev:
    branch: dev
  prod:
    branch: main
    links:
      app:
        url: https://shop.example.com
    promote:
      from: dev
      link: app
      checks:
        - name: Database
          paths: [server/db/]
          confirm: Have you reviewed the migrations and the backups?
          instructions: |
            Take a backup first, then promote again:
              taito-go db dump:prod backup.sql
        - name: Infrastructure
          paths: [terraform/**, taito.yaml, .taito/**]
"""

# The commits of the dev branch of the promote samples: more than the
# summary lists.
PROMOTE_COMMITS = [
    ("server/db/deploy/orders.sql", "Add the orders table"),
    ("server/src/orders.ts", "List the orders of a customer"),
    ("server/src/orders.test.ts", "Test the order list"),
    ("client/src/orders.tsx", "Show the orders page"),
    ("client/src/order.tsx", "Show one order"),
    ("client/src/menu.tsx", "Link the orders page from the menu"),
    ("server/src/export.ts", "Export the orders as CSV"),
    ("client/src/export.tsx", "Add the export button"),
    ("server/src/orders.ts", "Sort the orders by date"),
    ("client/src/orders.tsx", "Show an empty state without orders"),
    ("docs/orders.md", "Describe the orders page"),
]

# Sample name, arguments, the answers to its questions, and what to do to
# the repository before it.
PROMOTE_SAMPLES = [
    ("promote-check", ["promote:prod", "--check"], [], None),
    ("promote-declined", ["promote:prod"], ["n"], None),
    ("promote-diverged", ["promote:prod"], [], "hotfix"),
    ("promote", ["promote:prod"], ["y", "y"], "undo-hotfix"),
    ("promote-again", ["promote:prod"], [], None),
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


def git(directory, env, *args):
    subprocess.run(["git", *args], cwd=directory, env=env, check=True, capture_output=True)


def commit(directory, env, file, message):
    path = directory / file
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(message + "\n")
    git(directory, env, "add", "--all")
    git(directory, env, "commit", "--quiet", "--message", message)


def answer(command, directory, env, answers):
    """Runs command in a pseudo-terminal and types the answers to its questions."""
    answers = list(answers)
    master, slave = pty.openpty()
    process = subprocess.Popen(command, cwd=directory, env=env, stdin=slave, stdout=slave, stderr=slave)
    os.close(slave)
    output, asked = b"", 0
    while True:
        ready, _, _ = select.select([master], [], [], 0.2)
        if ready:
            try:
                data = os.read(master, 4096)
            except OSError:
                data = b""
            if not data:
                break
            output += data
        elif process.poll() is not None:
            break
        elif output.count(b"[y/N]") > asked and answers:
            # The question is complete once the command is quiet: the terminal
            # echoes the answer at once, also into the middle of a line that
            # is still being written.
            asked += 1
            os.write(master, (answers.pop(0) + "\n").encode())
    process.wait()
    os.close(master)
    return output.decode().replace("\r\n", "\n")


def promote_samples(work, env):
    """Writes the promote samples, from a repository with a dev and a main branch."""
    # Fixed names and dates make the commits the same on every run.
    env = dict(
        env,
        GIT_CONFIG_GLOBAL=os.devnull,
        GIT_CONFIG_SYSTEM=os.devnull,
        GIT_AUTHOR_NAME="Ada",
        GIT_AUTHOR_EMAIL="ada@example.com",
        GIT_COMMITTER_NAME="Ada",
        GIT_COMMITTER_EMAIL="ada@example.com",
        GIT_AUTHOR_DATE="2026-12-01T12:00:00Z",
        GIT_COMMITTER_DATE="2026-12-01T12:00:00Z",
    )
    upstream, project = work / "upstream", work / "promote" / "shop"
    upstream.mkdir()
    project.mkdir(parents=True)
    git(upstream, env, "init", "--quiet", "--bare", "--initial-branch=main")
    git(project, env, "init", "--quiet", "--initial-branch=main")
    # The remote has the address of a repository on GitHub, which the
    # summary links to, and Git reaches the directory instead.
    git(project, env, "remote", "add", "origin", "https://github.com/acme/shop.git")
    git(project, env, "config", f"url.{upstream}.insteadOf", "https://github.com/acme/shop.git")
    (project / "taito.yaml").write_text(PROMOTE_CONFIG)
    commit(project, env, "README.md", "Start the shop")
    git(project, env, "push", "--quiet", "origin", "main")
    git(project, env, "switch", "--quiet", "--create", "dev")
    for file, message in PROMOTE_COMMITS:
        commit(project, env, file, message)
    git(project, env, "push", "--quiet", "origin", "dev")
    start = subprocess.run(["git", "rev-parse", "main"], cwd=project, env=env, capture_output=True, text=True).stdout.strip()

    for name, args, answers, before in PROMOTE_SAMPLES:
        if before == "hotfix":
            git(project, env, "switch", "--quiet", "main")
            commit(project, env, "server/src/fix.ts", "Fix the checkout")
            git(project, env, "push", "--quiet", "origin", "main")
            git(project, env, "switch", "--quiet", "dev")
        elif before == "undo-hotfix":
            git(project, env, "push", "--quiet", "--force", "origin", start + ":refs/heads/main")
            git(project, env, "branch", "--force", "main", start)
        text = answer([str(TAITO), *args], project, env, answers)
        text = text.replace(str(project), "/home/me/shop")
        (OUT / f"{name}.ansi").write_text("$ taito-go " + " ".join(args) + "\n" + text.strip("\n") + "\n")
        print(f"{name}.ansi")


def main():
    OUT.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory() as work:
        work = pathlib.Path(work).resolve()
        project = work / "shop"
        shutil.copytree(DOCS / "scripts" / "sample-project", project)
        home = work / "home"
        home.mkdir()
        env = dict(os.environ, TAITO_AGENT="0", HOME=str(home), CLICOLOR_FORCE="1", LC_ALL="C.UTF-8")
        env.pop("NO_COLOR", None)
        for name, args in SAMPLES:
            run = subprocess.run([str(TAITO), *args], cwd=project, env=env, capture_output=True, text=True)
            text = run.stdout + run.stderr
            text = text.replace(str(project), "/home/me/shop")
            directories = sorted({d.rstrip("/") for d in os.environ.get("PATH", "").split(os.pathsep) if d.startswith("/")}, key=len, reverse=True)
            text = re.sub("(?:" + "|".join(map(re.escape, directories)) + ")/", "/usr/local/bin/", text)
            text = re.sub(r"\b[0-9a-f]{40}\b", "0000000", text)
            text = re.sub(r"darwin/arm64|linux/amd64|linux/arm64", "linux/amd64", text)
            lines = repad(text.strip("\n").split("\n"))
            (OUT / f"{name}.ansi").write_text("$ taito-go " + " ".join(args) + "\n" + "\n".join(lines) + "\n")
            print(f"{name}.ansi")
        promote_samples(work, env)


if __name__ == "__main__":
    main()
