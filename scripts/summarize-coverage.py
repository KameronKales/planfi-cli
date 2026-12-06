"""Summarize Go cross-package statement coverage from a go test -coverprofile file."""
import argparse
from collections import defaultdict
import json
import os
from pathlib import Path
import sys

MODULE_PREFIX = "github.com/KameronKales/planfi-cli"


def parse_coverprofile(text):
    """Merge statement blocks across packages and return total + per-package stats."""
    lines = [line.strip() for line in text.splitlines() if line.strip()]
    if not lines or not lines[0].startswith("mode:"):
        raise ValueError("invalid Go coverprofile: missing mode header")

    blocks = {}
    for line in lines[1:]:
        parts = line.rsplit(" ", 2)
        if len(parts) != 3:
            raise ValueError(f"malformed coverprofile line: {line!r}")
        loc, stmts_s, count_s = parts
        stmts, count = int(stmts_s), int(count_s)
        if stmts < 0 or count < 0:
            raise ValueError(f"negative statement or hit count in line: {line!r}")
        prev_stmts, prev_hit = blocks.get(loc, (stmts, False))
        blocks[loc] = (max(prev_stmts, stmts), prev_hit or count > 0)

    if not blocks:
        raise ValueError("coverprofile contains zero statement blocks")

    pkg_total = defaultdict(int)
    pkg_hit = defaultdict(int)
    for loc, (stmts, hit) in blocks.items():
        file_path = loc.rsplit(":", 1)[0].replace("\\", "/")
        pkg = file_path.rsplit("/", 1)[0] if "/" in file_path else "."
        if pkg == MODULE_PREFIX:
            pkg = "."
        elif pkg.startswith(MODULE_PREFIX + "/"):
            pkg = pkg[len(MODULE_PREFIX) + 1:]
        pkg_total[pkg] += stmts
        if hit:
            pkg_hit[pkg] += stmts

    total_stmts = sum(pkg_total.values())
    hit_stmts = sum(pkg_hit.values())
    total_pct = round(100.0 * hit_stmts / total_stmts, 2) if total_stmts else 0.0

    packages = []
    for pkg in sorted(pkg_total, key=lambda p: (pkg_hit[p] / pkg_total[p] if pkg_total[p] else 0.0, p)):
        tot = pkg_total[pkg]
        hit = pkg_hit[pkg]
        pct = round(100.0 * hit / tot, 2) if tot else 0.0
        packages.append({
            "package": pkg,
            "hit_statements": hit,
            "total_statements": tot,
            "coverage_pct": pct,
        })

    return {
        "total_hit_statements": hit_stmts,
        "total_statements": total_stmts,
        "total_coverage_pct": total_pct,
        "packages": packages,
    }


def format_markdown(summary, min_total=None):
    status = "PASS"
    if min_total is not None and summary["total_coverage_pct"] < min_total:
        status = f"FAIL (< {min_total:.1f}% floor)"
    lines = [
        f"### Go Test Coverage - {summary['total_coverage_pct']:.2f}% ({summary['total_hit_statements']}/{summary['total_statements']} statements) [{status}]",
        "",
        "| Package | Coverage | Statements |",
        "| --- | ---: | ---: |",
    ]
    for row in summary["packages"]:
        lines.append(f"| `{row['package']}` | {row['coverage_pct']:.1f}% | {row['hit_statements']}/{row['total_statements']} |")
    return "\n".join(lines) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("profile", type=Path, help="Path to go test -coverprofile output")
    parser.add_argument("--json-out", type=Path, help="Optional JSON summary output path")
    parser.add_argument("--min-total", type=float, default=None, help="Fail if total statement coverage percent is below this floor")
    args = parser.parse_args()

    summary = parse_coverprofile(args.profile.read_text(encoding="utf-8"))
    if args.json_out:
        args.json_out.write_text(json.dumps(summary, indent=2) + "\n", encoding="utf-8")

    md = format_markdown(summary, min_total=args.min_total)
    print(md)
    summary_path = os.environ.get("GITHUB_STEP_SUMMARY")
    if summary_path:
        with open(summary_path, "a", encoding="utf-8") as stream:
            stream.write(md)

    if args.min_total is not None and summary["total_coverage_pct"] < args.min_total:
        print(
            f"ERROR: total Go statement coverage {summary['total_coverage_pct']:.2f}% is below required floor {args.min_total:.2f}%",
            file=sys.stderr,
        )
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
