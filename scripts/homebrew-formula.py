#!/usr/bin/env python3
"""Generate the binary formula from a published PlanFi checksum manifest."""
import argparse
from pathlib import Path
import re

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("version")
parser.add_argument("checksums", type=Path)
args = parser.parse_args()
if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?", args.version):
    parser.error("invalid release version")
checksums = {}
for line in args.checksums.read_text().splitlines():
    digest, filename = line.split("  ", 1)
    if not re.fullmatch(r"[a-f0-9]{64}", digest) or filename in checksums:
        parser.error("invalid or duplicate archive checksum")
    checksums[filename] = digest

print(f'''class Planfi < Formula
  desc "Local financial planning engine for retirement, investments and household cash flow"
  homepage "https://github.com/KameronKales/planfi-cli"
  version "{args.version}"
  license "MIT"''')
for system, platform in [("macos", "darwin"), ("linux", "linux")]:
    print(f"\n  on_{system} do")
    for cpu, arch in [("arm", "arm64"), ("intel", "amd64")]:
        filename = f"planfi-{args.version}-{platform}-{arch}.zip"
        print(f'''    on_{cpu} do
      url "https://github.com/KameronKales/planfi-cli/releases/download/v{args.version}/{filename}"
      sha256 "{checksums[filename]}"
    end''')
    print("  end")
print('''
  def install
    bin.install "planfi"
    pkgshare.install "examples"
    doc.install "docs", "THIRD-PARTY-NOTICES", "RUNTIME-NOTICES.txt"
  end

  test do
    assert_equal "planfi #{version}", shell_output("#{bin}/planfi version").strip
    assert_match "Projected net worth", shell_output("#{bin}/planfi demo")
  end
end''')
