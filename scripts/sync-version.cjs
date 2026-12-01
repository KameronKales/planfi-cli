const fs = require("node:fs");
const { version } = require("../package.json");

fs.writeFileSync("cmd/planfi/VERSION", version + "\n");
