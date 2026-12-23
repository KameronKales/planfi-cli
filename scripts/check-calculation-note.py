"""Check Changesets frontmatter validity and a PR's numerical-impact note.

Run from a Git checkout with its base SHA.
"""
import json
from pathlib import Path
import re
import subprocess
import sys

VALID_BUMPS = {"major", "minor", "patch"}
FRONTMATTER_RE = re.compile(r"^---[ \t]*\r?\n(.*?)^---[ \t]*(?:\r?\n|$)", re.S | re.M)


def _unquote_yaml_scalar(token):
    token = token.strip()
    if not token:
        return None
    if token[0] in ("'", '"'):
        quote = token[0]
        if len(token) < 2 or token[-1] != quote:
            return None
        inner = token[1:-1]
        if quote in inner:
            return None
        return inner
    if "'" in token or '"' in token:
        return None
    return token


def load_workspace_packages(root=Path(".")):
    pkg_json = Path(root) / "package.json"
    if not pkg_json.is_file():
        return {"planfi-cli"}
    data = json.loads(pkg_json.read_text(encoding="utf-8"))
    name = (data.get("name") or "").strip()
    return {name} if name else {"planfi-cli"}


def validate_changeset_frontmatter(path, raw_bytes, valid_packages):
    """Validate that a .changeset/*.md file has valid Changesets YAML frontmatter."""
    if raw_bytes.startswith(b"\xef\xbb\xbf"):
        return "UTF-8 BOM before frontmatter '---' breaks Changesets parsing"
    try:
        text = raw_bytes.decode("utf-8")
    except UnicodeDecodeError as exc:
        return f"not valid UTF-8 ({exc})"

    match = FRONTMATTER_RE.match(text)
    if not match:
        return "missing or unclosed YAML frontmatter '---' delimiters"

    seen = set()
    for line in match.group(1).splitlines():
        stripped = line.strip()
        if not stripped or stripped.startswith("#"):
            continue
        if line[0] in (" ", "\t") or stripped.startswith("-") or ":" not in stripped:
            return f"invalid frontmatter line {line!r} (expected '\"<package>\": major|minor|patch')"
        raw_key, raw_val = stripped.split(":", 1)
        pkg = _unquote_yaml_scalar(raw_key)
        bump = _unquote_yaml_scalar(raw_val)
        if not pkg:
            return f"invalid package key in frontmatter line {line!r}"
        if pkg in seen:
            return f"duplicate package {pkg!r} in frontmatter"
        seen.add(pkg)
        if pkg not in valid_packages:
            expected = ", ".join(sorted(valid_packages))
            return f"unknown package {pkg!r} (not in workspace; expected {expected})"
        if bump not in VALID_BUMPS:
            return f"invalid release bump {raw_val.strip()!r} for {pkg!r} (expected major, minor, or patch)"

    if not seen:
        expected = ", ".join(sorted(valid_packages))
        return f"empty frontmatter (expected '\"{expected}\": major|minor|patch')"
    return None


def validate_all_changesets(root=Path(".")):
    root_path = Path(root)
    changeset_dir = root_path / ".changeset"
    if not changeset_dir.is_dir():
        return []
    valid_packages = load_workspace_packages(root_path)
    errors = []
    for path in sorted(changeset_dir.glob("*.md")):
        if path.name == "README.md" or not path.is_file():
            continue
        err = validate_changeset_frontmatter(path, path.read_bytes(), valid_packages)
        if err:
            errors.append((path.relative_to(root_path).as_posix(), err))
    return errors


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
    invalid = validate_all_changesets(Path("."))
    if invalid:
        details = "\n".join(f"- {rel}: {err}" for rel, err in invalid)
        sys.exit(
            "Invalid changeset frontmatter:\n"
            + details
            + '\nUse workspace package "planfi-cli" and bump major, minor, or patch.'
        )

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
