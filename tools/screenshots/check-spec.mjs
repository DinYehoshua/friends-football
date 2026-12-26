#!/usr/bin/env node
// Validate a filled feature spec: every acceptance-criteria row must
// have a method, a result (pass/fail/not-verifiable) and evidence.
// Usage: node tools/screenshots/check-spec.mjs docs/specs/<feature>.md
import { readFileSync } from "node:fs";

const path = process.argv[2];
if (!path) {
  console.error("usage: check-spec.mjs <spec.md>");
  process.exit(2);
}
const text = readFileSync(path, "utf8");
const section = text.split(/^### Acceptance criteria\s*$/m)[1];
if (!section) {
  console.error("FAIL: no '### Acceptance criteria' section");
  process.exit(1);
}
const rows = section
  .split("\n")
  .filter((l) => /^\|\s*[A-Za-z]+\d+\s*\|/.test(l));
if (rows.length === 0) {
  console.error("FAIL: no criteria rows found");
  process.exit(1);
}
const methods = ["assertion", "flow", "screenshot", "unit", "manual-only"];
const results = ["pass", "fail", "not-verifiable"];
let bad = 0;
for (const row of rows) {
  const cells = row.split("|").slice(1, -1).map((c) => c.trim());
  const [id, criterion, method, result, evidence] = cells;
  const problems = [];
  if (!criterion) problems.push("empty criterion");
  if (!methods.includes(method)) problems.push(`bad method "${method}"`);
  if (!results.includes(result)) problems.push(`bad/empty result "${result}"`);
  if (!evidence) problems.push("empty evidence");
  if (problems.length) {
    bad++;
    console.error(`FAIL ${id}: ${problems.join(", ")}`);
  }
}
if (bad) {
  console.error(`${bad}/${rows.length} criteria incomplete in ${path}`);
  process.exit(1);
}
console.log(`OK: ${rows.length} criteria complete in ${path}`);
