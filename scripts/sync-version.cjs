const fs = require("node:fs");
const { version } = require("../package.json");

const guide = "docs/operations.md";
const text = fs.readFileSync(guide, "utf8");
const pin = /github\.com\/KameronKales\/planfi-cli\/planning@v[0-9][0-9A-Za-z.+-]*/g;
if ((text.match(pin) || []).length !== 1) {
  throw new Error("Expected one pinned planning module in " + guide);
}
const dependency = "github.com/KameronKales/planfi-cli/planning@v" + version;
fs.writeFileSync(guide, text.replace(pin, dependency));
fs.writeFileSync("cmd/planfi/VERSION", version + "\n");
