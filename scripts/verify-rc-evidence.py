"""Verify one complete Actions attempt for the current Changesets release PR."""
import argparse
import json
import re
import subprocess
import sys
from urllib.parse import urlencode

BRANCH = "changeset-release/main"
WORKFLOW = ".github/workflows/contributor-checks.yml"
GATES = {
    "candidate-results": ["Record candidate gate results"],
    "candidate": ["Validate candidate PR and dispatch"],
    "check-go-coverage": [
        "Verify candidate checkout", "Test the CLI and library",
        "Summarize Go test coverage", "Verify the SQLite-free build", "Check Go source",
    ],
    "check-go-race": [
        "Verify candidate checkout",
        "Run race detector on storage, household, planning, CLI, cmd and MCP",
        "Verify golden SQLite upgrade and receipt replay corpus",
    ],
    "check-conformance": [
        "Verify candidate checkout",
        "Run the two-household developer example",
        "Verify Draft 2020-12 schemas and TypeScript/Python codegen parity",
        "Run the documented CLI walkthroughs",
        "Run TypeScript and Python SDK end-to-end tests",
        "Verify statutory rules, household policies and model assumptions",
        "Exercise conformance negative control",
        "Check monthly funding boundaries",
        "Reproduce peer decision benchmarks",
        "Replay the embedded agent integration guide",
        "Check named IRA withdrawal order with an independent optimizer",
        "Preserve decision-level conformance evidence",
    ],
    "check-policy-release": [
        "Verify candidate checkout", "Check calculation release notes", "Validate agent instructions",
        "Check release source coverage for all CLI targets", "Verify the generated public plan matches the schema",
        "Type-check an independent TypeScript consumer", "Rehearse release evidence verification",
        "Build and smoke-test the proposed release archives",
    ],
    "check": ["Summarize contributor gates"],
    "federal-tax-reference": ["Verify candidate checkout", "Cross-check federal tax fixtures with PSL Tax-Calculator"],
    "schema-compatibility": ["Verify candidate checkout", "Identify previous published release",
                             "Validate live operation contracts", "Compare published operation schemas",
                             "Preserve schema comparison"],
}


def require(condition, message):
    if not condition:
        raise ValueError(message)


def verify(repo, number, api):
    def candidate():
        pr = api(f"pulls/{number}")
        require(pr["state"] == "open" and pr["number"] == number, "candidate PR must be open")
        for side, branch in (("head", BRANCH), ("base", "main")):
            ref = pr[side]
            require(ref["ref"] == branch and ref["repo"]["full_name"].lower() == repo.lower(),
                    f"wrong PR {side} repository or branch")
        sha = pr["head"]["sha"]
        require(re.fullmatch(r"[0-9a-f]{40}", sha), "invalid candidate head SHA")
        return sha

    def pages(path, key):
        values = []
        for page in range(1, 10000):
            batch = api(f"{path}?per_page=100&page={page}")[key]
            values.extend(batch)
            if len(batch) < 100:
                return values
        raise ValueError(f"too many {key} to verify")

    sha = candidate()
    workflow = api("actions/workflows/contributor-checks.yml")
    require(workflow["path"] == WORKFLOW, "wrong workflow path")
    filters = urlencode(dict(event="workflow_dispatch", branch=BRANCH, head_sha=sha, per_page=1))
    runs_path = f"actions/workflows/{workflow['id']}/runs?{filters}"

    def latest():
        runs = api(runs_path)["workflow_runs"]
        require(runs, f"missing candidate dispatch for head {sha}")
        return runs[0]

    run = latest()
    attempt = run["run_attempt"]
    url = f"{run['html_url']}/attempts/{attempt}"
    require(run["head_sha"] == sha and run["head_branch"] == BRANCH, f"stale run head at {url}")
    require(run["repository"]["full_name"].lower() == repo.lower()
            and run["head_repository"]["full_name"].lower() == repo.lower()
            and run["event"] == "workflow_dispatch" and run["workflow_id"] == workflow["id"]
            and run["path"] == WORKFLOW, f"wrong workflow, repository or event at {url}")
    require(run["display_title"] == f"RC evidence for PR #{number} at {sha}", f"wrong dispatch inputs at {url}")
    path = f"actions/runs/{run['id']}"
    jobs = pages(f"{path}/attempts/{attempt}/jobs", "jobs")
    errors = []
    for name, gates in GATES.items():
        matches = [job for job in jobs if job["name"] == name]
        if len(matches) != 1:
            errors.append(f"missing or ambiguous job {name}")
            continue
        job = matches[0]
        if job["run_attempt"] != attempt or job["head_sha"] != sha:
            errors.append(f"{name} is from another attempt or head")
        if job["status"] != "completed" or job["conclusion"] != "success":
            errors.append(f"{name} {job['status']}/{job['conclusion']}")
        steps = job["steps"]
        for gate in gates:
            if sum(step["name"] == gate for step in steps) != 1:
                errors.append(f"{name} missing or ambiguous step {gate}")
        for step in steps:
            if step["status"] != "completed" or step["conclusion"] != "success":
                errors.append(f"{name} / {step['name']} {step['status']}/{step['conclusion']}")
    if run["status"] != "completed" or run["conclusion"] != "success":
        errors.append(f"run {run['status']}/{run['conclusion']}")
    require(not errors, f"{url}: " + "; ".join(errors))
    artifacts = pages(f"{path}/artifacts", "artifacts")
    for prefix in ("planning-conformance", "schema-compatibility"):
        name = f"{prefix}-{attempt}"
        require(any(a["name"] == name and not a["expired"] and a["size_in_bytes"] > 0 for a in artifacts),
                f"missing or expired report {name} at {url}")
    current = latest()
    require((current["id"], current["run_attempt"], current["status"], current["conclusion"]) ==
            (run["id"], attempt, "completed", "success"), "newer dispatch or attempt; verify again")
    require(candidate() == sha, "PR head moved during verification")
    return f"{sha} {url}"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo", required=True)
    parser.add_argument("--pr", required=True, type=int)
    args = parser.parse_args()
    if not re.fullmatch(r"[\w.-]+/[\w.-]+", args.repo) or args.pr < 1:
        parser.error("expected OWNER/REPO and a positive PR number")

    def api(path):
        data = subprocess.check_output(["gh", "api", f"repos/{args.repo}/{path}"], text=True)
        return json.loads(data)

    try:
        print(verify(args.repo, args.pr, api))
    except (ValueError, KeyError, TypeError, OSError, subprocess.CalledProcessError) as error:
        sys.exit(f"HOLD: {error}")


if __name__ == "__main__":
    main()
