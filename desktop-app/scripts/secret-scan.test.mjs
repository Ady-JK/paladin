import assert from "node:assert/strict";
import { test } from "node:test";
import { findSecrets } from "./secret-scan.mjs";

// Built at run time so this file never contains a literal that looks like a key.
const githubToken = "gh" + "p_" + "a".repeat(36);
const privateKey = "-----BEGIN RSA " + "PRIVATE KEY-----";

test("reports a credential-shaped value with its file and line, never the value", () => {
  const hits = findSecrets([{ path: "src/a.ts", text: `const ok = 1;\nconst t = "${githubToken}";\n` }]);
  assert.deepEqual(hits, [{ path: "src/a.ts", line: 2, kind: "GitHub token" }]);
  assert.ok(!JSON.stringify(hits).includes(githubToken));
});

test("recognises private key blocks", () => {
  const hits = findSecrets([{ path: "k.txt", text: privateKey + "\nabc\n" }]);
  assert.equal(hits[0]?.kind, "private key");
});

test("ordinary text and short prefixes are not reported", () => {
  const text = 'sk-learn is a library; ghp_ alone is a prefix; eyJ is base64 of {"';
  assert.deepEqual(findSecrets([{ path: "README.md", text }]), []);
});

test("allowlisted fixture files are skipped, other files are not", () => {
  const files = [
    { path: "core/internal/redact/redact_test.go", text: privateKey },
    { path: "core/internal/other.go", text: privateKey },
  ];
  const hits = findSecrets(files, ["core/internal/redact/redact_test.go"]);
  assert.deepEqual(
    hits.map((hit) => hit.path),
    ["core/internal/other.go"],
  );
});
