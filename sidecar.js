import { execFileSync } from "node:child_process";
const host = execFileSync("rustc", ["-vV"], { encoding: "utf8" }).match(
  /^host: (.+)$/m,
)[1];
const ext = process.platform === "win32" ? ".exe" : "";
execFileSync(
  "go",
  [
    "build",
    "-trimpath",
    "-o",
    "src-tauri/binaries/logicmap-cli-" + host + ext,
    ".",
  ],
  { stdio: "inherit" },
);
