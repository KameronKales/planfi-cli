"""Check a PR's numerical-impact note. Run from a Git checkout with its base SHA."""
import json
from pathlib import Path
import re
import subprocess
import sys


def reviewed_path(path):
    if path.suffix == ".go" and not path.name.endswith("_test.go"):
        return (path.parent == Path(".") and path.name != "version.go"
                or path.parts[0] in {"planning", "quotes"}
                or path.parts[:2] in {("internal", package) for package in (
                    "budget", "invest", "jsmath", "projection", "rental", "specialist", "validation")})
    return (path == Path("internal/invest/market.json")
            or path.suffix == ".json" and path.parts[:2] in {
                ("internal", "specialist"), ("internal", "rental"), ("internal", "validation")})


def main(base):
    diff = subprocess.check_output(
        ["git", "diff", "--no-renames", "--name-only", "-z", base + "...HEAD"])
    changed = [Path(path.decode()) for path in diff.split(b"\0") if path]
    if not any(map(reviewed_path, changed)):
        return
    pre = Path(".changeset/pre.json")
    released = set(json.loads(pre.read_text())["changesets"]) if pre.exists() else set()
    notes = [p for p in changed if p.parent == Path(".changeset") and p.suffix == ".md"
             and p.name != "README.md" and p.stem not in released and p.is_file()]
    for note in notes:
        if re.search(r"^Calculation impact:\s*\S", note.read_text(), re.MULTILINE):
            return
    sys.exit("Add or update a pending Changeset with a 'Calculation impact:' paragraph. "
             "Describe the affected results or the equivalence check. See docs/releases.md.")


if __name__ == "__main__":
    main(sys.argv[1])
