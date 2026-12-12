package cli_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var semverToPep440Re = regexp.MustCompile(`^([0-9]+\.[0-9]+\.[0-9]+)(?:-(alpha|beta|rc)\.([0-9]+))?$`)

func expectedPep440(t *testing.T, semver string) string {
	t.Helper()
	m := semverToPep440Re.FindStringSubmatch(strings.TrimSpace(semver))
	if m == nil {
		t.Fatalf("unexpected SemVer format in cmd/planfi/VERSION: %q", semver)
	}
	if m[2] == "" {
		return m[1]
	}
	tagMap := map[string]string{"alpha": "a", "beta": "b", "rc": "rc"}
	return m[1] + tagMap[m[2]] + m[3]
}

func TestSDKManifests(t *testing.T) {
	root := filepath.Clean("..")
	versionBytes, err := os.ReadFile(filepath.Join(root, "cmd", "planfi", "VERSION"))
	if err != nil {
		t.Fatal(err)
	}
	version := strings.TrimSpace(string(versionBytes))
	if version == "" {
		t.Fatal("cmd/planfi/VERSION is empty")
	}
	pep440 := expectedPep440(t, version)

	t.Run("typescript_package_json", func(t *testing.T) {
		tsDir := filepath.Join(root, "sdk", "typescript")
		raw, err := os.ReadFile(filepath.Join(tsDir, "package.json"))
		if err != nil {
			t.Fatal(err)
		}
		var pkg struct {
			Name         string            `json:"name"`
			Version      string            `json:"version"`
			Type         string            `json:"type"`
			License      string            `json:"license"`
			Engines      map[string]string `json:"engines"`
			Dependencies map[string]string `json:"dependencies"`
			Main         string            `json:"main"`
			Types        string            `json:"types"`
			Exports      map[string]struct {
				Types   string `json:"types"`
				Default string `json:"default"`
			} `json:"exports"`
			Files   []string          `json:"files"`
			Scripts map[string]string `json:"scripts"`
		}
		if err := json.Unmarshal(raw, &pkg); err != nil {
			t.Fatalf("invalid sdk/typescript/package.json: %v", err)
		}
		if pkg.Name != "planfi-client" {
			t.Fatalf("package.json name = %q, want planfi-client", pkg.Name)
		}
		if pkg.Version != version {
			t.Fatalf("package.json version = %q, want %q", pkg.Version, version)
		}
		if pkg.Type != "module" {
			t.Fatalf("package.json type = %q, want module", pkg.Type)
		}
		if pkg.License != "MIT" {
			t.Fatalf("package.json license = %q, want MIT", pkg.License)
		}
		if pkg.Engines["node"] != ">=22.0.0" {
			t.Fatalf("package.json engines.node = %q, want >=22.0.0", pkg.Engines["node"])
		}
		if pkg.Dependencies == nil || len(pkg.Dependencies) != 0 {
			t.Fatalf("package.json dependencies = %#v, want empty object", pkg.Dependencies)
		}
		if pkg.Main != "./client.ts" || pkg.Types != "./client.ts" {
			t.Fatalf("package.json main/types = (%q, %q), want (./client.ts, ./client.ts)", pkg.Main, pkg.Types)
		}
		rootExport, ok := pkg.Exports["."]
		if !ok || rootExport.Types != "./client.ts" || rootExport.Default != "./client.ts" {
			t.Fatalf("package.json exports[\".\"] = %+v, want {Types:./client.ts Default:./client.ts}", rootExport)
		}
		for _, wantFile := range []string{"client.ts", "tsconfig.json", "README.md"} {
			if !slices.Contains(pkg.Files, wantFile) {
				t.Fatalf("package.json files %v missing %q", pkg.Files, wantFile)
			}
		}
		for _, f := range pkg.Files {
			if _, err := os.Stat(filepath.Join(tsDir, f)); err != nil {
				t.Fatalf("declared package.json file %q missing: %v", f, err)
			}
		}
		if pkg.Scripts["test"] != "node test_client.ts" {
			t.Fatalf("package.json scripts.test = %q, want %q", pkg.Scripts["test"], "node test_client.ts")
		}
	})

	t.Run("typescript_tsconfig_json", func(t *testing.T) {
		tsDir := filepath.Join(root, "sdk", "typescript")
		raw, err := os.ReadFile(filepath.Join(tsDir, "tsconfig.json"))
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			CompilerOptions struct {
				Target                    string `json:"target"`
				Module                    string `json:"module"`
				ModuleResolution          string `json:"moduleResolution"`
				Strict                    bool   `json:"strict"`
				NoEmit                    bool   `json:"noEmit"`
				SkipLibCheck              bool   `json:"skipLibCheck"`
				AllowImportingTsExtension bool   `json:"allowImportingTsExtensions"`
			} `json:"compilerOptions"`
			Include []string `json:"include"`
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			t.Fatalf("invalid sdk/typescript/tsconfig.json: %v", err)
		}
		if cfg.CompilerOptions.Target != "ES2022" {
			t.Fatalf("tsconfig target = %q, want ES2022", cfg.CompilerOptions.Target)
		}
		if cfg.CompilerOptions.Module != "NodeNext" || cfg.CompilerOptions.ModuleResolution != "NodeNext" {
			t.Fatalf("tsconfig module/moduleResolution = (%q, %q), want (NodeNext, NodeNext)", cfg.CompilerOptions.Module, cfg.CompilerOptions.ModuleResolution)
		}
		if !cfg.CompilerOptions.Strict || !cfg.CompilerOptions.NoEmit || !cfg.CompilerOptions.SkipLibCheck {
			t.Fatalf("tsconfig strict/noEmit/skipLibCheck must all be true: %+v", cfg.CompilerOptions)
		}
		for _, wantFile := range []string{"client.ts", "test_client.ts"} {
			if !slices.Contains(cfg.Include, wantFile) {
				t.Fatalf("tsconfig include %v missing %q", cfg.Include, wantFile)
			}
		}
		for _, f := range cfg.Include {
			if _, err := os.Stat(filepath.Join(tsDir, f)); err != nil {
				t.Fatalf("tsconfig include file %q missing: %v", f, err)
			}
		}
	})

	t.Run("python_pyproject_toml", func(t *testing.T) {
		pyDir := filepath.Join(root, "sdk", "python")
		pyProjectPath := filepath.Join(pyDir, "pyproject.toml")
		raw, err := os.ReadFile(pyProjectPath)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		for _, want := range []string{
			`[build-system]`,
			`requires = ["setuptools>=61"]`,
			`build-backend = "setuptools.build_meta"`,
			`[project]`,
			`name = "planfi-client"`,
			`version = "` + pep440 + `"`,
			`readme = "README.md"`,
			`requires-python = ">=3.11"`,
			`license = { text = "MIT" }`,
			`dependencies = []`,
			`[tool.setuptools]`,
			`py-modules = ["planfi_client"]`,
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("sdk/python/pyproject.toml missing %q", want)
			}
		}
		for _, f := range []string{"planfi_client.py", "README.md"} {
			if _, err := os.Stat(filepath.Join(pyDir, f)); err != nil {
				t.Fatalf("declared python package file %q missing: %v", f, err)
			}
		}

		python, err := exec.LookPath("python3")
		if err != nil {
			t.Skip("python3 unavailable for tomllib and import check")
		}
		script := `
import importlib, pathlib, sys, tomllib
py_dir = pathlib.Path(sys.argv[1])
want_version = sys.argv[2]
data = tomllib.loads((py_dir / "pyproject.toml").read_text(encoding="utf-8"))
assert data["build-system"]["requires"] == ["setuptools>=61"], data["build-system"]
assert data["build-system"]["build-backend"] == "setuptools.build_meta", data["build-system"]
proj = data["project"]
assert proj["name"] == "planfi-client", proj
assert proj["version"] == want_version, (proj["version"], want_version)
assert proj["requires-python"] == ">=3.11", proj
assert proj["dependencies"] == [], proj
assert proj["readme"] == "README.md", proj
assert proj["license"] == {"text": "MIT"}, proj
assert data["tool"]["setuptools"]["py-modules"] == ["planfi_client"], data["tool"]
for mod in data["tool"]["setuptools"]["py-modules"]:
    assert (py_dir / f"{mod}.py").is_file(), mod
sys.path.insert(0, str(py_dir))
client_mod = importlib.import_module("planfi_client")
assert hasattr(client_mod, "PlanFiClient")
assert hasattr(client_mod, "PlanFiError")
`
		if out, err := exec.CommandContext(t.Context(), python, "-c", script, pyDir, pep440).CombinedOutput(); err != nil {
			t.Fatalf("python3 tomllib/import check failed: %s: %v", out, err)
		}
	})

	t.Run("sync_version_script", func(t *testing.T) {
		node, err := exec.LookPath("node")
		if err != nil {
			t.Skip("node unavailable for scripts/sync-version.cjs test")
		}
		tmp := t.TempDir()
		for _, rel := range []string{
			"package.json",
			filepath.Join("docs", "operations.md"),
			filepath.Join("cmd", "planfi", "VERSION"),
			filepath.Join("sdk", "typescript", "package.json"),
			filepath.Join("sdk", "python", "pyproject.toml"),
		} {
			data, err := os.ReadFile(filepath.Join(root, rel))
			if err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(tmp, rel)
			if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dst, data, 0600); err != nil {
				t.Fatal(err)
			}
		}

		scriptPath, err := filepath.Abs(filepath.Join(root, "scripts", "sync-version.cjs"))
		if err != nil {
			t.Fatal(err)
		}
		checkJS := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const { semverToPep440, syncVersion } = require(process.argv[1]);
const tmpRoot = process.argv[2];

assert.equal(semverToPep440("0.1.0-rc.28"), "0.1.0rc28");
assert.equal(semverToPep440("1.2.3-alpha.4"), "1.2.3a4");
assert.equal(semverToPep440("2.0.0-beta.12"), "2.0.0b12");
assert.equal(semverToPep440("1.0.0"), "1.0.0");
assert.throws(() => semverToPep440("1.0.0-preview.1"));

for (const [semver, pep440] of [
  ["0.2.0-alpha.1", "0.2.0a1"],
  ["0.2.0-beta.3", "0.2.0b3"],
  ["0.2.0-rc.5", "0.2.0rc5"],
  ["1.0.0", "1.0.0"],
]) {
  const pkgPath = path.join(tmpRoot, "package.json");
  const pkg = JSON.parse(fs.readFileSync(pkgPath, "utf8"));
  pkg.version = semver;
  fs.writeFileSync(pkgPath, JSON.stringify(pkg, null, 2) + "\n");

  const res = syncVersion(tmpRoot);
  assert.deepEqual(res, { version: semver, pep440 });

  assert.equal(fs.readFileSync(path.join(tmpRoot, "cmd", "planfi", "VERSION"), "utf8"), semver + "\n");
  assert.ok(fs.readFileSync(path.join(tmpRoot, "docs", "operations.md"), "utf8").includes("github.com/KameronKales/planfi-cli/planning@v" + semver));
  const tsPkg = JSON.parse(fs.readFileSync(path.join(tmpRoot, "sdk", "typescript", "package.json"), "utf8"));
  assert.equal(tsPkg.version, semver);
  const pyText = fs.readFileSync(path.join(tmpRoot, "sdk", "python", "pyproject.toml"), "utf8");
  assert.ok(pyText.includes('version = "' + pep440 + '"'), pyText);
}
`
		if out, err := exec.CommandContext(t.Context(), node, "-e", checkJS, scriptPath, tmp).CombinedOutput(); err != nil {
			t.Fatalf("sync-version.cjs test failed: %s: %v", out, err)
		}
	})
}
