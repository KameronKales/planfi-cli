#!/usr/bin/env python3
"""Package standalone Go applications using the reviewed source manifest."""
import argparse
import hashlib
import os
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
import re
import shutil
import sys
import subprocess
import tempfile
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo

SOURCE = Path(__file__).resolve().parents[1]
TARGETS = [(system, arch) for system in ("darwin", "linux", "windows")
           for arch in ("amd64", "arm64")]
APP = "planfi"
ENTRY = "./cmd/planfi"
BUILD_ENV = dict(os.environ, CGO_ENABLED="0", GOWORK="off", GOFLAGS="",
                 GOTOOLCHAIN="local", GOEXPERIMENT="", GOENV="off", GOAMD64="v1", GOARM64="v8.0")


def go(args, cwd, env=BUILD_ENV):
    return subprocess.check_output(["go", *args], cwd=cwd, env=env, text=True)


def required_cli_sources():
    # Query the same package and build settings as the release executable.
    # Standalone development tools outside its dependency graph stay optional.
    fields = ("GoFiles", "CgoFiles", "CFiles", "CXXFiles", "MFiles", "HFiles",
              "FFiles", "SFiles", "SwigFiles", "SwigCXXFiles", "SysoFiles", "EmbedFiles")
    template = "{{if .Module}}{{if .Module.Main}}{{$dir := .Dir}}" + "".join(
        '{{range .' + field + '}}{{println (printf "%s/%s" $dir .)}}{{end}}' for field in fields
    ) + "{{end}}{{end}}"
    files = set()
    for system, arch in TARGETS:
        env = dict(BUILD_ENV, GOOS=system, GOARCH=arch)
        output = go(["list", "-mod=readonly", "-buildvcs=false", "-deps", "-f", template, ENTRY], SOURCE, env)
        files.update(Path(line).relative_to(SOURCE).as_posix() for line in output.splitlines() if line)
    return files


def check_cli_sources(manifest, required):
    missing = sorted(required.difference(manifest))
    if missing:
        raise ValueError("Release manifest omits CLI build inputs:\n" + "\n".join(missing))


def archive(path, members):
    with ZipFile(path, "w", compression=ZIP_DEFLATED) as bundle:
        for name, data, mode in sorted(members):
            entry = ZipInfo(name)  # fixed timestamp, no host account or xattrs
            entry.create_system = 3
            entry.external_attr = (0o100000 | mode) << 16
            entry.compress_type = ZIP_DEFLATED
            bundle.writestr(entry, data)


def license_notices(source, entry, env):
    goroot = Path(go(["env", "GOROOT"], source, env).strip())
    go_license = next(p for p in [goroot / "LICENSE", goroot.parent / "LICENSE"] if p.is_file())
    docs = [("Go", go_license)]
    if (goroot / "PATENTS").is_file():
        docs.append(("Go", goroot / "PATENTS"))
    modules = go(["list", "-buildvcs=false", "-deps", "-f", "{{with .Module}}{{.Path}}\t{{.Dir}}{{end}}", entry], source, env)
    for line in sorted(set(modules.splitlines()) - {""}):
        module, directory = line.split("\t")
        if Path(directory) == source:
            continue
        root = Path(directory)
        licenses = sorted(p for p in root.iterdir() if p.is_file() and any(
            word in p.name.upper() for word in ("LICENSE", "COPYING", "NOTICE", "PATENTS")))
        if not licenses:
            raise ValueError(f"No license found for {module}")
        docs.extend((module, path) for path in licenses)
    return b"\n\n".join(label.encode() + b" / " + path.name.encode() + b"\n\n" + path.read_bytes()
                         for label, path in docs)


def binary(task):
    version, system, arch, work = task
    name = APP
    source = work / name
    target = work / "builds" / f"{name}-{system}-{arch}"
    target.mkdir(parents=True)
    executable = name + (".exe" if system == "windows" else "")
    env = dict(BUILD_ENV, GOOS=system, GOARCH=arch)
    go(["build", "-p", "3", "-trimpath", "-buildvcs=false", "-ldflags=-s -w -buildid=",
        "-o", str(target / executable), ENTRY], source, env)
    members = [(executable, (target / executable).read_bytes(), 0o755),
               ("RUNTIME-NOTICES.txt", license_notices(source, ENTRY, env), 0o644)]
    for directory in ("security-contributions", "security-personal-return", "security-report"):
        for path in sorted((source / "examples" / directory).glob("*.json")):
            members.append((path.relative_to(source).as_posix(), path.read_bytes(), 0o644))
    # The staging tree only contains files approved by release-files.txt.
    documents = sorted((source / "docs").rglob("*.md")) + sorted((source / "docs/assets").iterdir())
    example_root = source / "examples"
    examples = sorted(path for path in example_root.iterdir() if path.suffix in {".json", ".csv"})
    examples += sorted((example_root / "retirement-spending").glob("*.json"))
    examples.append(example_root / "go-household/main.go")
    examples += sorted((source / "examples/financial-cases").iterdir())
    examples += sorted(path for path in (source / "examples/benchmarks").rglob("*") if path.is_file())
    verification = sorted((source / "scripts/verification").glob("*.py"))
    references = ["LICENSE", "README.md", "CONTRIBUTING.md", "THIRD-PARTY-NOTICES", "go.mod",
                  "internal/specialist/tax-rules-2026.json", "testdata/tax-conformance.json",
                  "examples/ecb-household-rates.xml",
                  "scripts/check-withdrawal-order-reference.py"]
    for path in [*(source / name for name in references), *documents, *examples, *verification]:
        members.append((path.relative_to(source).as_posix(), path.read_bytes(), 0o644))
    archive(work / "dist" / f"{name}-{version}-{system}-{arch}.zip", members)
    print(f"Built {name} for {system}/{arch}", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, default=SOURCE / "dist",
                        help="Parent directory for the versioned release")
    parser.add_argument("--sign-key", type=Path, help="Sign SHA256SUMS with a project-owned SSH release key")
    parser.add_argument("--check-sources", action="store_true",
                        help="Check CLI dependencies and embedded files for all release targets without packaging")
    args = parser.parse_args()
    version = (SOURCE / "cmd/planfi/VERSION").read_text().strip()
    if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?", version):
        raise ValueError("Invalid release version in cmd/planfi/VERSION")
    required = next(line.split()[1] for line in (SOURCE / "go.mod").read_text().splitlines()
                    if line.startswith("go "))
    if go(["env", "GOVERSION"], SOURCE).strip() != "go" + required:
        raise ValueError(f"Release builds use Go {required}")
    manifest = (SOURCE / "release-files.txt").read_text().splitlines()
    if len(set(manifest)) != len(manifest):
        raise ValueError("Duplicate release manifest entry")
    for item in manifest:
        path = SOURCE / item
        if not item or Path(item).is_absolute() or ".." in Path(item).parts or path.resolve() != path or not path.is_file():
            raise ValueError(f"Invalid release manifest entry: {item}")
    required = required_cli_sources()
    check_cli_sources(manifest, required)
    if args.check_sources:
        print(f"PASS release manifest includes {len(required)} CLI build inputs across {len(TARGETS)} release targets")
        return
    output = args.output.resolve()
    output.mkdir(parents=True, exist_ok=True)
    destination = output / version
    with tempfile.TemporaryDirectory(dir=output) as directory:
        work = Path(directory).resolve()
        dist = work / "dist"
        dist.mkdir()
        source = work / APP
        for item in manifest:
            dest = source / item
            dest.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(SOURCE / item, dest)
        go(["test", "-mod=readonly", "./..."], source)
        go(["vet", "-mod=readonly", "./..."], source)
        archive(dist / f"{APP}-{version}-source.zip",
                [(f"{APP}/{item}", (source / item).read_bytes(), 0o755 if item.startswith("scripts/") else 0o644)
                 for item in manifest])
        with ThreadPoolExecutor(2) as pool:
            list(pool.map(binary, [(version, system, arch, work) for system, arch in TARGETS]))
        checksums = [f"{hashlib.sha256(p.read_bytes()).hexdigest()}  {p.name}"
                     for p in sorted(dist.glob("*.zip"))]
        (dist / "SHA256SUMS").write_bytes(("\n".join(checksums) + "\n").encode("ascii"))
        if args.sign_key:
            subprocess.run(["ssh-keygen", "-Y", "sign", "-f", str(args.sign_key.resolve()),
                            "-n", "planfi-release", str(dist / "SHA256SUMS")], check=True)
        subprocess.run([sys.executable, str(source / "scripts/smoke-release.py"), str(dist)],
                       check=True)
        if destination.exists():
            for p in dist.iterdir():
                prior = destination / p.name
                if not prior.is_file() or prior.read_bytes() != p.read_bytes():
                    raise ValueError(f"Different release already exists at {destination}; use a fresh --output or version")
        else:
            dist.rename(destination)
    print(f"Release ready at {destination}")


if __name__ == "__main__":
    main()
