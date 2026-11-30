// Local, offline check for credential-shaped values in tracked files. It uses
// no external service and prints only the file, line and kind of a finding,
// never the matched text. It supplements, and does not replace, a dedicated
// scanner or a review of history.
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import path from "node:path";
import process from "node:process";
import { fileURLToPath } from "node:url";

const PATTERNS = [
  ["AWS access key id", /AKIA[0-9A-Z]{16}/],
  ["GitHub token", /gh[pousr]_[A-Za-z0-9]{30,}/],
  ["GitHub fine-grained token", /github_pat_[A-Za-z0-9_]{40,}/],
  ["Slack token", /xox[baprs]-[A-Za-z0-9-]{10,}/],
  ["Anthropic key", /sk-ant-[A-Za-z0-9_-]{20,}/],
  ["OpenAI-style key", /\bsk-[A-Za-z0-9]{32,}/],
  ["Google API key", /AIza[0-9A-Za-z_-]{35}/],
  ["private key", /-----BEGIN (?:RSA |EC |OPENSSH |DSA )?PRIVATE KEY-----/],
  ["JSON web token", /eyJ[A-Za-z0-9_-]{20,}\.eyJ[A-Za-z0-9_-]{20,}\./],
];

// Redaction tests need realistic-looking (fake) values to prove they are masked.
export const FIXTURE_FILES = [
  "core/internal/memory/hardening_test.go",
  "core/internal/redact/redact_test.go",
  "core/internal/tools/shell_jobs_test.go",
  "desktop-app/scripts/secret-scan.test.mjs",
];

const SKIPPED = /(^|\/)(pnpm-lock\.yaml|go\.sum)$|\.(png|jpe?g|gif|ico|wasm|gz|woff2?|onnx|ort|bin)$/i;

/** @param {{path: string, text: string}[]} files @param {string[]} allow */
export function findSecrets(files, allow = []) {
  const hits = [];
  for (const file of files) {
    if (allow.includes(file.path)) continue;
    const lines = file.text.split("\n");
    lines.forEach((text, index) => {
      for (const [kind, pattern] of PATTERNS) {
        if (pattern.test(text)) hits.push({ path: file.path, line: index + 1, kind });
      }
    });
  }
  return hits;
}

function trackedFiles(root) {
  const names = execFileSync("git", ["ls-files", "-z"], { cwd: root, maxBuffer: 1 << 28 })
    .toString()
    .split("\0");
  const files = [];
  for (const name of names) {
    if (!name || SKIPPED.test(name)) continue;
    try {
      files.push({ path: name, text: readFileSync(path.join(root, name), "utf8") });
    } catch {
      // A tracked path deleted in the working tree has nothing to scan.
    }
  }
  return files;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..");
  const hits = findSecrets(trackedFiles(root), FIXTURE_FILES);
  for (const hit of hits) process.stderr.write(`${hit.path}:${hit.line}: possible ${hit.kind}\n`);
  if (hits.length > 0) process.exit(1);
  process.stdout.write("secret-scan: no credential-shaped values in tracked files\n");
}
