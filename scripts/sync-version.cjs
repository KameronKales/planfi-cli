const fs = require("node:fs");
const path = require("node:path");

function semverToPep440(semver) {
  const trimmed = String(semver).trim();
  const match = /^([0-9]+\.[0-9]+\.[0-9]+)(?:-(alpha|beta|rc)\.([0-9]+))?$/.exec(trimmed);
  if (!match) {
    throw new Error(`Unsupported SemVer for PEP 440 conversion: ${semver}`);
  }
  const [, base, preTag, preNum] = match;
  if (!preTag) {
    return base;
  }
  const tagMap = { alpha: "a", beta: "b", rc: "rc" };
  return `${base}${tagMap[preTag]}${preNum}`;
}

function updatePyprojectVersion(text, pep440Version) {
  const lines = text.split(/\r?\n/);
  let inProject = false;
  let replaced = 0;
  const updated = lines.map((line) => {
    const section = /^\s*\[([^\]]+)\]\s*$/.exec(line);
    if (section) {
      inProject = section[1].trim() === "project";
      return line;
    }
    if (inProject && /^\s*version\s*=\s*"[^"]*"\s*$/.test(line)) {
      replaced += 1;
      return `version = "${pep440Version}"`;
    }
    return line;
  });
  if (replaced !== 1) {
    throw new Error(`Expected one [project] version entry in sdk/python/pyproject.toml, found ${replaced}`);
  }
  return updated.join("\n");
}

function syncVersion(rootDir = path.resolve(__dirname, ".."), explicitVersion) {
  const rootPkg = JSON.parse(fs.readFileSync(path.join(rootDir, "package.json"), "utf8"));
  const version = explicitVersion ?? rootPkg.version;
  const pep440 = semverToPep440(version);

  const guide = path.join(rootDir, "docs", "operations.md");
  const text = fs.readFileSync(guide, "utf8");
  const pin = /github\.com\/KameronKales\/planfi-cli\/planning@v[0-9][0-9A-Za-z.+-]*/g;
  if ((text.match(pin) || []).length !== 1) {
    throw new Error("Expected one pinned planning module in " + guide);
  }
  const dependency = "github.com/KameronKales/planfi-cli/planning@v" + version;
  fs.writeFileSync(guide, text.replace(pin, dependency));

  fs.writeFileSync(path.join(rootDir, "cmd", "planfi", "VERSION"), version + "\n");

  const tsPkgPath = path.join(rootDir, "sdk", "typescript", "package.json");
  const tsPkg = JSON.parse(fs.readFileSync(tsPkgPath, "utf8"));
  tsPkg.version = version;
  fs.writeFileSync(tsPkgPath, JSON.stringify(tsPkg, null, 2) + "\n");

  const pyProjectPath = path.join(rootDir, "sdk", "python", "pyproject.toml");
  const pyProjectText = fs.readFileSync(pyProjectPath, "utf8");
  fs.writeFileSync(pyProjectPath, updatePyprojectVersion(pyProjectText, pep440));

  return { version, pep440 };
}

if (require.main === module) {
  syncVersion();
}

module.exports = {
  semverToPep440,
  syncVersion,
  updatePyprojectVersion,
};
