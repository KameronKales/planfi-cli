"""Deterministic PR policy verifier and independent reviewer verdict gate."""
import argparse
import json
import os
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(os.environ.get("PLANFI_REPO_ROOT") or Path(__file__).resolve().parents[1])
TRUSTED_ASSOCIATIONS = {"OWNER", "MEMBER", "COLLABORATOR"}

ISSUE_LINK_RE = re.compile(r"(?i)(?:\b(?:closes|fixes|resolves)\s+#[1-9][0-9]*\b|#[1-9][0-9]*\b)")
EVIDENCE_RE = re.compile(r"(?i)(?:verification|conformance|go test|test evidence)")
FLOAT64_FIELD_RE = re.compile(r"^\s*[A-Z][A-Za-z0-9_]*\s+(?:\[\]|\*)?float64\b")
OP_CASE_RE = re.compile(r'^\s*case\s+"([a-z0-9-]+)"\s*:')
SECRET_PATTERNS = [
    re.compile(r"\b(?:ghp_[A-Za-z0-9_]{8,}|gho_[A-Za-z0-9_]{8,}|github_pat_[A-Za-z0-9_]{8,}|sk-[A-Za-z0-9_-]{16,}|AKIA[0-9A-Z]{16})\b"),
    re.compile(r"postgres(?:ql)?://[^/\s:@]+:[^/\s@]+@"),
    re.compile(r"\b(?:APCA_[A-Z0-9_]*\s*=\s*[\"']?[A-Za-z0-9_-]{12,}|PK[A-Z0-9]{18,})\b"),
    re.compile(r"-----BEGIN [A-Z ]*PRIVATE KEY-----"),
    re.compile(r"(?:/Users/[A-Za-z0-9._-]+/|/home/[A-Za-z0-9._-]+/|C:\\Users\\[A-Za-z0-9._-]+\\)"),
]
RAW_XML_DECODER_RE = re.compile(r"\bxml\.NewDecoder\s*\(")
VERDICT_RE = re.compile(r"(?i)\bVerdict\s*[:—-]\s*`?(APPROVE|REQUEST_CHANGES)`?")
INDEPENDENT_REVIEWER_RE = re.compile(r"(?im)^\s*(?:[-*]\s*)?\*{0,2}Independent-Reviewer\*{0,2}\s*:\s*`?([A-Za-z0-9._/@:-]+)`?")
SHA_RE = re.compile(r"\b([0-9a-f]{7,40})\b")
DOC_RUNNER_RE = re.compile(r"(?:python[23]?|py -3|node|ruby|bash|sh)\s+(?:\S*/)?(?:examples/)?[\w-]+\.(?:py|[cm]?js|rb|sh)\b|\]\([^)]*examples/[^)]*\.py\)")
VALID_CHANGESET_BUMPS = {"major", "minor", "patch"}
CHANGESET_FRONTMATTER_RE = re.compile(r"^---[ \t]*\r?\n(.*?)^---[ \t]*(?:\r?\n|$)", re.S | re.M)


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


def load_workspace_packages(root=ROOT):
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

    match = CHANGESET_FRONTMATTER_RE.match(text)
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
        if bump not in VALID_CHANGESET_BUMPS:
            return f"invalid release bump {raw_val.strip()!r} for {pkg!r} (expected major, minor, or patch)"

    if not seen:
        expected = ", ".join(sorted(valid_packages))
        return f"empty frontmatter (expected '\"{expected}\": major|minor|patch')"
    return None


def validate_workspace_changesets(root=ROOT):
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


def parse_unified_diff(diff_text):
    """Return {file_path: [(line_no, added_line_text), ...]} and set of new files."""
    added_by_file = {}
    new_files = set()
    pending_file = None
    current_file = None
    line_no = 0
    for raw in diff_text.splitlines():
        if raw.startswith("diff --git "):
            current_file = None
            pending_file = None
            m = re.match(r"^diff --git a/.+ b/(.+)$", raw)
            if m:
                pending_file = m.group(1).strip()
            continue
        if raw.startswith("new file mode ") or raw.startswith("--- /dev/null"):
            if pending_file:
                new_files.add(pending_file)
            continue
        if raw.startswith("+++ /dev/null"):
            current_file = None
            continue
        if raw.startswith("+++ b/"):
            current_file = raw[6:].strip()
            pending_file = current_file
            added_by_file.setdefault(current_file, [])
            continue
        if raw.startswith("@@ "):
            m = re.search(r"\+(\d+)", raw)
            line_no = int(m.group(1)) if m else 1
            continue
        if current_file is None or raw.startswith("\\ No newline at end of file"):
            continue
        if raw.startswith("+") and not raw.startswith("+++"):
            added_by_file[current_file].append((line_no, raw[1:]))
            line_no += 1
        elif not raw.startswith("-"):
            line_no += 1
    return added_by_file, new_files


def check_verdicts(reviews, pr_author, head_sha, require_verdict=False):
    """Validate structured planfi-pr-reviewer verdicts against author and head SHA."""
    findings = []
    if not reviews:
        if require_verdict:
            findings.append({
                "file": ".github/workflows/pr-reviewer-gate.yml",
                "line": 1,
                "category": "missing_verdict",
                "failure_mode": "No independent planfi-pr-reviewer verdict found for current head commit",
                "minimal_fix": f"Run planfi-pr-reviewer on {head_sha[:12]} and submit a non-author 'Verdict: APPROVE' PR review bound to the SHA.",
            })
        return findings

    valid_approval = False
    latest_blocking = []

    for rev in reviews:
        assoc = (rev.get("author_association") or "").strip().upper()
        if assoc and assoc not in TRUSTED_ASSOCIATIONS:
            continue
        author = (rev.get("author") or "").strip().lower()
        body = rev.get("body") or ""
        state = (rev.get("state") or "").upper()
        commit_id = (rev.get("commit_id") or "").strip().lower()

        if state in ("DISMISSED", "PENDING"):
            continue

        verdict = None
        if state in ("APPROVED", "APPROVE"):
            verdict = "APPROVE"
        elif state in ("CHANGES_REQUESTED", "REQUEST_CHANGES"):
            verdict = "REQUEST_CHANGES"
        else:
            m = VERDICT_RE.search(body)
            if m:
                verdict = m.group(1).upper()
        if not verdict:
            continue

        sha_matches = False
        target = (head_sha or "").strip().lower()
        if target:
            if commit_id and (target.startswith(commit_id) or commit_id.startswith(target)):
                sha_matches = True
            else:
                for token in SHA_RE.findall(body.lower()):
                    if target.startswith(token) or token.startswith(target):
                        sha_matches = True
                        break
        else:
            sha_matches = True

        if verdict == "REQUEST_CHANGES":
            if sha_matches:
                valid_approval = False
                latest_blocking.append({
                    "file": "PR",
                    "line": 1,
                    "category": "request_changes_verdict",
                    "failure_mode": f"Reviewer {author or 'unknown'} returned REQUEST_CHANGES on current head {head_sha[:12]}",
                    "minimal_fix": "Address all blocking review findings, push a new commit, and obtain a fresh APPROVE verdict.",
                })
            continue

        # Verdict is APPROVE: check non-author (or attested independent factory session) and head SHA binding.
        if pr_author and author == pr_author.strip().lower():
            is_attested_session = state == "COMMENTED" and bool(INDEPENDENT_REVIEWER_RE.search(body))
            if not is_attested_session:
                latest_blocking.append({
                    "file": "PR",
                    "line": 1,
                    "category": "self_approval",
                    "failure_mode": f"PR author {pr_author} cannot self-approve their own PR",
                    "minimal_fix": "Obtain a non-author APPROVE verdict, or for a single-operator factory reviewer session post a COMMENTED PR review with 'Independent-Reviewer: <agent/model>' and 'Verdict: APPROVE' bound to the head SHA.",
                })
                continue

        if not sha_matches:
            latest_blocking.append({
                "file": "PR",
                "line": 1,
                "category": "stale_verdict",
                "failure_mode": f"Reviewer APPROVE verdict does not match current head SHA {head_sha[:12]}",
                "minimal_fix": f"Re-run planfi-pr-reviewer on head commit {head_sha[:12]} and record a fresh APPROVE verdict.",
            })
            continue

        valid_approval = True
        latest_blocking = []

    if valid_approval:
        return []
    if latest_blocking:
        return latest_blocking
    if require_verdict:
        return [{
            "file": "PR",
            "line": 1,
            "category": "missing_verdict",
            "failure_mode": "No valid independent APPROVE verdict bound to current head SHA",
            "minimal_fix": f"Record a non-author 'Verdict: APPROVE' referencing {head_sha[:12]}.",
        }]
    return []


def evaluate_pr(
    *,
    pr_number,
    head_sha,
    pr_author="",
    pr_body="",
    head_ref="",
    diff_text="",
    release_files=None,
    ops_schema_text=None,
    ops_schema_test_text=None,
    reviews=None,
    require_independent_verdict=False,
    is_first_commit=True,
    check_sources_error=None,
    calc_note_error=None,
    invalid_changesets=None,
    unformatted_go_files=None,
    stale_generate_files=None,
):
    findings = []
    added_by_file, new_files = parse_unified_diff(diff_text)
    is_release_pr = head_ref == "changeset-release/main"

    # 1. Scope & ticket link.
    if not is_release_pr:
        if not ISSUE_LINK_RE.search(pr_body or ""):
            findings.append({
                "file": "PR_BODY",
                "line": 1,
                "category": "missing_ticket_link",
                "failure_mode": "PR description does not reference a linked or closing GitHub issue (#N)",
                "minimal_fix": "Add 'Closes #<issue>' (or reference the tracked issue) in the PR body.",
            })
        if not EVIDENCE_RE.search(pr_body or ""):
            findings.append({
                "file": "PR_BODY",
                "line": 1,
                "category": "missing_evidence",
                "failure_mode": "PR description is missing test/conformance verification evidence",
                "minimal_fix": "Include a Verification section summarizing go test, go vet, and conformance results.",
            })

    # 2. Typed API & money contract lint (float64 in public planning/ or cli/ops_*.go).
    for path, lines in added_by_file.items():
        if path.endswith("_test.go") or path.endswith("model_gen.go"):
            continue
        is_public_wire = (
            (path.startswith("planning/") and path.endswith(".go"))
            or (path.startswith("cli/ops_") and path.endswith(".go") and path != "cli/ops_schema.go")
        )
        if not is_public_wire:
            continue
        for ln, text in lines:
            if "allow-float64:" in text:
                continue
            if FLOAT64_FIELD_RE.match(text):
                findings.append({
                    "file": path,
                    "line": ln,
                    "category": "float64_contract",
                    "failure_mode": f"Raw float64 field added to public wire contract: {text.strip()}",
                    "minimal_fix": "Use planning.USD, planning.Balance, or planning.CurrencyAmount (or add '// allow-float64: <reason>' if genuinely non-monetary).",
                })

    # 3. Unregistered CLI operation check across cli/ops.go and cli/ops_*.go domain dispatchers.
    op_dispatch_files = [
        path for path in sorted(added_by_file)
        if (path == "cli/ops.go" or (path.startswith("cli/ops_") and path.endswith(".go")))
        and path not in ("cli/ops_schema.go", "cli/ops_typescript.go")
        and not path.endswith("_test.go")
    ]
    if op_dispatch_files:
        schema_txt = ops_schema_text if ops_schema_text is not None else (ROOT / "cli/ops_schema.go").read_text()
        if ops_schema_text is None:
            for extra_op_file in sorted((ROOT / "cli").glob("ops_*.go")):
                if extra_op_file.name.endswith("_test.go") or extra_op_file.name == "ops_schema.go":
                    continue
                txt = extra_op_file.read_text()
                if "registerOperation(" in txt:
                    schema_txt += "\n" + txt
        test_txt = ops_schema_test_text if ops_schema_test_text is not None else (ROOT / "cli/ops_schema_test.go").read_text()
        if ops_schema_test_text is None:
            for extra_test_file in sorted((ROOT / "cli").glob("ops_*_test.go")):
                if extra_test_file.name == "ops_schema_test.go":
                    continue
                test_txt += "\n" + extra_test_file.read_text()
        for path in op_dispatch_files:
            for ln, text in added_by_file[path]:
                m = OP_CASE_RE.match(text)
                if not m:
                    continue
                op_name = m.group(1)
                if f'"{op_name}"' not in schema_txt:
                    findings.append({
                        "file": path,
                        "line": ln,
                        "category": "unregistered_op",
                        "failure_mode": f"Operation {op_name!r} added in {path} is not registered in cli/ops_schema.go or via registerOperation()",
                        "minimal_fix": f"Register {op_name!r} via registerOperation() in its domain/feature file (or cli/ops_schema.go) and add contract test coverage.",
                    })
                elif f'"{op_name}"' not in test_txt:
                    findings.append({
                        "file": "cli/ops_schema_test.go",
                        "line": 1,
                        "category": "unregistered_op",
                        "failure_mode": f"Operation {op_name!r} is missing contract coverage in cli/ops_schema_test.go (or cli/ops_*_test.go)",
                        "minimal_fix": f"Add a public request/result fixture for {op_name!r} in TestOperationContracts or a domain cli/ops_*_test.go.",
                    })

    # 4. Packaging: release-files.txt coverage.
    if check_sources_error:
        findings.append({
            "file": "release-files.txt",
            "line": 1,
            "category": "missing_release_files",
            "failure_mode": f"Release source coverage failed: {check_sources_error}",
            "minimal_fix": "Add all new distributable source files, docs, skills, and fixtures to release-files.txt.",
        })
    elif release_files is not None:
        manifest = set(release_files)
        for nf in sorted(new_files):
            if nf.startswith(("docs/", "examples/", ".agents/skills/", "planning/", "cli/")) and nf not in manifest:
                findings.append({
                    "file": "release-files.txt",
                    "line": 1,
                    "category": "missing_release_files",
                    "failure_mode": f"New distributable file {nf!r} is missing from release-files.txt",
                    "minimal_fix": f"Add {nf} to release-files.txt.",
                })

    # 5a. Changeset frontmatter validation.
    for cs_path, cs_err in (invalid_changesets or []):
        findings.append({
            "file": cs_path,
            "line": 1,
            "category": "invalid_changeset",
            "failure_mode": f"Invalid changeset frontmatter: {cs_err}",
            "minimal_fix": 'Use valid Changesets YAML frontmatter with workspace package "planfi-cli" and bump major, minor, or patch (e.g., \'"planfi-cli": minor\').',
        })

    # 5b. Calculation impact / Changeset check.
    if calc_note_error and not (invalid_changesets and calc_note_error.startswith("Invalid changeset")):
        findings.append({
            "file": ".changeset",
            "line": 1,
            "category": "missing_changeset",
            "failure_mode": f"Calculation release note check failed: {calc_note_error}",
            "minimal_fix": "Add a Changeset under .changeset/ documenting the 'Calculation impact:' for changed formulas.",
        })

    # 6. Secret & personal household path scan on added lines.
    for path, lines in added_by_file.items():
        if path.endswith("_test.go") or path.startswith("scripts/test-"):
            continue
        for ln, text in lines:
            for pat in SECRET_PATTERNS:
                if pat.search(text):
                    findings.append({
                        "file": path,
                        "line": ln,
                        "category": "secret_or_household_leak",
                        "failure_mode": "Added line matches a credential or personal home-directory path pattern",
                        "minimal_fix": "Remove credentials and replace personal paths with synthetic fixtures or temporary directories.",
                    })
                    break

    # 6b. User-facing docs must show direct CLI commands (mirrors scripts/check-cli-examples.py).
    for path, lines in added_by_file.items():
        if path != "README.md" and not (path.startswith("docs/") and path.endswith(".md")):
            continue
        if path == "docs/releases.md" or path.startswith("docs/adr/"):
            continue
        for ln, text in lines:
            if DOC_RUNNER_RE.search(text):
                findings.append({
                    "file": path,
                    "line": ln,
                    "category": "doc_cli_example_runner",
                    "failure_mode": f"User-facing doc references a helper script instead of a direct CLI command: {text.strip()}",
                    "minimal_fix": "Show the direct `planfi` CLI command (with jq if needed) instead of invoking an external or examples/*.py script.",
                })

    # 6c. Go formatting check on changed .go files.
    for gf in sorted(unformatted_go_files or []):
        findings.append({
            "file": gf,
            "line": 1,
            "category": "gofmt_unformatted",
            "failure_mode": f"Go source file {gf!r} is not formatted with gofmt",
            "minimal_fix": f"Run `gofmt -w {gf}` and commit the formatted file.",
        })

    # 6d. Generated planning model cleanliness when plan schema inputs change.
    for sf in sorted(stale_generate_files or []):
        findings.append({
            "file": sf,
            "line": 1,
            "category": "stale_go_generate",
            "failure_mode": f"Generated file {sf!r} is out of sync with `go generate ./planning`",
            "minimal_fix": "Run `go generate ./planning` and commit the regenerated output.",
        })

    # 6e. Bounded XML decoder check in planning/ parsers.
    for path, lines in added_by_file.items():
        if not (path.startswith("planning/") and path.endswith(".go")):
            continue
        if path.endswith("_test.go") or path == "planning/ofx_investment.go":
            continue
        for ln, text in lines:
            if RAW_XML_DECODER_RE.search(text):
                findings.append({
                    "file": path,
                    "line": ln,
                    "category": "unbounded_xml_decoder",
                    "failure_mode": f"Raw xml.NewDecoder call added in {path} without bounded OFX/XML guards",
                    "minimal_fix": "Use decodeBoundedOFX (depth, node, transaction, and DOCTYPE caps) instead of raw xml.NewDecoder.",
                })

    # 7. Independent reviewer verdict verification.
    findings.extend(check_verdicts(reviews or [], pr_author, head_sha, require_verdict=require_independent_verdict))

    categories = sorted({f["category"] for f in findings})
    verdict = "REQUEST_CHANGES" if findings else "APPROVE"
    return {
        "pr_number": pr_number,
        "head_sha": head_sha,
        "verdict": verdict,
        "blocking_categories": categories,
        "findings": findings,
        "is_first_commit": bool(is_first_commit),
    }


def format_sticky_comment(result):
    lines = [
        "<!-- planfi-pr-review-gate -->",
        f"## PR Reviewer Gate — `{result['verdict']}`",
        "",
        f"- **Checked commit:** `{result['head_sha']}`",
        f"- **Blocking categories:** {', '.join(f'`{c}`' for c in result['blocking_categories']) if result['blocking_categories'] else 'none'}",
        "",
    ]
    if result["findings"]:
        lines.append("### Blocking findings")
        for f in result["findings"]:
            lines.append(f"- `{f['file']}:{f['line']}` (`{f['category']}`): {f['failure_mode']} — **Fix:** {f['minimal_fix']}")
    else:
        lines.append("All deterministic PR policy checks passed on this commit.")
    return "\n".join(lines) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-sha", required=True)
    parser.add_argument("--head-sha", required=True)
    parser.add_argument("--pr", type=int, default=0)
    parser.add_argument("--pr-author", default="")
    parser.add_argument("--head-ref", default="")
    parser.add_argument("--pr-body-file", type=Path)
    parser.add_argument("--reviews-json", type=Path)
    parser.add_argument("--result-out", type=Path, required=True)
    parser.add_argument("--comment-out", type=Path)
    parser.add_argument("--require-independent-verdict", action="store_true")
    parser.add_argument("--is-first-commit", action="store_true")
    args = parser.parse_args()

    diff_text = subprocess.check_output(
        ["git", "diff", "--unified=0", f"{args.base_sha}...{args.head_sha}"],
        cwd=ROOT,
        text=True,
    )
    pr_body = args.pr_body_file.read_text() if args.pr_body_file and args.pr_body_file.exists() else ""
    reviews = json.loads(args.reviews_json.read_text()) if args.reviews_json and args.reviews_json.exists() else []

    check_sources_error = None
    src_proc = subprocess.run([sys.executable, str(ROOT / "scripts/package-release.py"), "--check-sources"],
                              cwd=ROOT, capture_output=True, text=True)
    if src_proc.returncode != 0:
        check_sources_error = (src_proc.stderr or src_proc.stdout).strip()

    invalid_changesets = validate_workspace_changesets(ROOT)

    calc_note_error = None
    calc_proc = subprocess.run([sys.executable, str(ROOT / "scripts/check-calculation-note.py"), args.base_sha],
                               cwd=ROOT, capture_output=True, text=True)
    if calc_proc.returncode != 0:
        calc_note_error = (calc_proc.stderr or calc_proc.stdout).strip()

    changed_paths, _ = parse_unified_diff(diff_text)
    go_targets = [
        p for p in sorted(changed_paths)
        if p.endswith(".go") and not p.endswith("_gen.go") and (ROOT / p).is_file()
    ]
    unformatted_go_files = []
    if go_targets:
        fmt_proc = subprocess.run(["gofmt", "-l", *go_targets], cwd=ROOT, capture_output=True, text=True)
        if fmt_proc.returncode == 0:
            unformatted_go_files = [line.strip() for line in fmt_proc.stdout.splitlines() if line.strip()]

    stale_generate_files = []
    schema_triggers = any(
        p.startswith("internal/planwire/") or p in ("planning/generate.go", "planning/plan_schema.json")
        for p in changed_paths
    )
    if schema_triggers:
        gen_proc = subprocess.run(["go", "generate", "./planning"], cwd=ROOT, capture_output=True, text=True)
        if gen_proc.returncode == 0:
            diff_gen = subprocess.run(["git", "diff", "--name-only", "--", "planning/"], cwd=ROOT, capture_output=True, text=True)
            stale_generate_files = [line.strip() for line in diff_gen.stdout.splitlines() if line.strip()]
            if stale_generate_files:
                subprocess.run(["git", "checkout", "--", "planning/"], cwd=ROOT, capture_output=True, text=True)

    result = evaluate_pr(
        pr_number=args.pr,
        head_sha=args.head_sha,
        pr_author=args.pr_author,
        pr_body=pr_body,
        head_ref=args.head_ref,
        diff_text=diff_text,
        release_files=[line.strip() for line in (ROOT / "release-files.txt").read_text().splitlines() if line.strip()],
        reviews=reviews,
        require_independent_verdict=args.require_independent_verdict,
        is_first_commit=args.is_first_commit,
        check_sources_error=check_sources_error,
        calc_note_error=calc_note_error,
        invalid_changesets=invalid_changesets,
        unformatted_go_files=unformatted_go_files,
        stale_generate_files=stale_generate_files,
    )

    args.result_out.write_text(json.dumps(result, indent=2) + "\n")
    comment = format_sticky_comment(result)
    if args.comment_out:
        args.comment_out.write_text(comment)
    print(comment)
    if "GITHUB_STEP_SUMMARY" in os.environ:
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a") as stream:
            stream.write(comment)
    return 0 if result["verdict"] == "APPROVE" else 1


if __name__ == "__main__":
    sys.exit(main())
