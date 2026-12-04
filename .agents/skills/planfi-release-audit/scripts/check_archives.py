"""Compare a PlanFi release directory with a reviewed checkout, without extracting or executing files."""
import argparse
from hashlib import sha256
from pathlib import Path
import re
from zipfile import ZipFile


def require(condition, message):
    if not condition:
        raise ValueError(message)


def read_manifest(source):
    entries = (source / "release-files.txt").read_text().splitlines()
    require(len(entries) == len(set(entries)), "Duplicate source manifest entry")
    hashes = {}
    for name in entries:
        path = source / name
        require(name and not Path(name).is_absolute() and ".." not in Path(name).parts
                and path.resolve() == path and path.is_file(), "Invalid source manifest path")
        hashes[name] = sha256(path.read_bytes()).digest()
    return hashes


def binary_support(names):
    # Distribution contract mirrored from scripts/package-release.py. An intentional
    # packaging change needs independent review before extending this selection.
    security_input_dirs = {"examples/security-contributions", "examples/security-personal-return", "examples/security-report"}
    security_inputs = {name for name in names if Path(name).parent.as_posix() in security_input_dirs and name.endswith(".json")}
    fixed = {"LICENSE", "README.md", "CONTRIBUTING.md", "THIRD-PARTY-NOTICES", "go.mod",
             "internal/specialist/tax-rules-2026.json", "testdata/tax-conformance.json",
             "examples/ecb-household-rates.xml",
             "scripts/check-withdrawal-order-reference.py", "examples/go-household/main.go"}
    return fixed | security_inputs | {name for name in names if (
        (name.startswith("docs/") and name.endswith(".md"))
        or name.startswith("docs/assets/")
        or (Path(name).parent == Path("examples") and name.endswith((".json", ".csv")))
        or (name.startswith("examples/retirement-spending/") and name.endswith(".json"))
        or (name.startswith("scripts/verification/") and name.endswith(".py"))
        or name.startswith("examples/financial-cases/")
        or name.startswith("examples/benchmarks/")
    )}


def audit(source, dist):
    version = (source / "cmd/planfi/VERSION").read_text().strip()
    require(re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?", version), "Invalid version")
    prefix = f"planfi-{version}-"
    targets = {prefix + os_name + "-" + arch + ".zip":
               "planfi.exe" if os_name == "windows" else "planfi"
               for os_name in ("darwin", "linux", "windows") for arch in ("amd64", "arm64")}
    source_zip = prefix + "source.zip"
    expected = set(targets) | {source_zip}
    sums = {}
    for line in (dist / "SHA256SUMS").read_text().splitlines():
        digest, name = line.split()
        require(name in expected and name not in sums and re.fullmatch("[0-9a-f]{64}", digest),
                "Unexpected or duplicate checksum record")
        sums[name] = digest
    require(set(sums) == expected, "Incomplete release checksum manifest")
    extras = {p.name for p in dist.iterdir()} - expected - {"SHA256SUMS", "SHA256SUMS.sig"}
    require(not extras, f"Release directory contains {len(extras)} unexpected entries")
    hashes = read_manifest(source)
    support = binary_support(hashes)
    for name, digest in sorted(sums.items()):
        path = dist / name
        require(path.is_file() and not path.is_symlink(), "Expected a regular release archive")
        require(sha256(path.read_bytes()).hexdigest() == digest, f"{name}: checksum mismatch")
        with ZipFile(path) as archive:
            members = archive.namelist()
            require(len(members) == len(set(members)), f"{name}: duplicate archive member")
            require(archive.testzip() is None, f"{name}: ZIP integrity failure")
            if name == source_zip:
                expected_members = {"planfi/" + item for item in hashes}
                documents = hashes.keys()
                directory = "planfi/"
            else:
                expected_members = support | {targets[name], "RUNTIME-NOTICES.txt"}
                documents = support
                directory = ""
            require(set(members) == expected_members, f"{name}: archive member list differs from expected")
            for item in archive.infolist():
                require((item.external_attr >> 16) & 0o170000 == 0o100000,
                        f"{name}: non-regular archive member")
            for item in documents:
                require(sha256(archive.read(directory + item)).digest() == hashes[item],
                        f"{name}: reviewed file differs at {item}")
            if name != source_zip:
                require(archive.getinfo(targets[name]).file_size and archive.getinfo("RUNTIME-NOTICES.txt").file_size,
                        f"{name}: empty binary or runtime notices")
    print(f"{version}: seven archive hashes and member lists verified; "
          f"{len(hashes)} source files and {len(support)} support files per binary matched the checkout.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source", type=Path, help="Reviewed CLI checkout at the release revision")
    parser.add_argument("dist", type=Path, help="Dedicated version directory containing SHA256SUMS")
    args = parser.parse_args()
    audit(args.source.resolve(), args.dist.resolve())
