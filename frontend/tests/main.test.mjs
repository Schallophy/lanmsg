// Frontend logic tests.
//
// The frontend is plain ES modules with no build step, so the functions under
// test are extracted from main.js and evaluated here.

import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";
import assert from "node:assert/strict";

const here = dirname(fileURLToPath(import.meta.url));
const source = readFileSync(
  join(here, "..", "..", "cmd", "lanmsg", "frontend", "dist", "main.js"),
  "utf8"
);

// Pull the pure functions out of the module. They are declared as top-level
// function expressions, so they can be evaluated in isolation.
function extract(name) {
  const re = new RegExp(`^function ${name}\\([\\s\\S]*?\\n\\}`, "m");
  const m = source.match(re);
  if (!m) throw new Error(`could not find ${name} in main.js`);
  return m[0];
}

function extractConst(name) {
  const re = new RegExp(`^const ${name} = [^;]+;`, "m");
  const m = source.match(re);
  if (!m) throw new Error(`could not find ${name} in main.js`);
  return m[0];
}

const parts = [
  extractConst("TOKEN_RE"),
  extract("splitImageTokens"),
  extract("findFile"),
  extract("formatSize"),
  extract("statusLabel"),
].join("\n");

const scope = new Function(`${parts}
  return { splitImageTokens, findFile, formatSize, statusLabel };`)();

const { splitImageTokens, findFile, formatSize, statusLabel } = scope;

// --- splitImageTokens ---

{
  const parts = splitImageTokens("before [[img:abc]] after");
  assert.equal(parts.length, 3);
  assert.equal(parts[0].text, "before ");
  assert.equal(parts[1].token, "abc");
  assert.equal(parts[2].text, " after");
}

{
  // An image at the start.
  const parts = splitImageTokens("[[img:x]]tail");
  assert.equal(parts[0].token, "x");
  assert.equal(parts[1].text, "tail");
}

{
  // An image at the end.
  const parts = splitImageTokens("head[[img:x]]");
  assert.equal(parts[0].text, "head");
  assert.equal(parts[1].token, "x");
}

{
  // Two images.
  const parts = splitImageTokens("a[[img:1]]b[[img:2]]c");
  assert.equal(parts.filter((p) => p.token).length, 2);
  assert.equal(parts.filter((p) => p.text).length, 3);
}

{
  // No image at all.
  const parts = splitImageTokens("plain text");
  assert.equal(parts.length, 1);
  assert.equal(parts[0].text, "plain text");
}

{
  // Empty text.
  assert.deepEqual(splitImageTokens(""), []);
}

{
  // The regex must not carry state between calls.
  const first = splitImageTokens("[[img:1]]");
  const second = splitImageTokens("[[img:2]]");
  assert.equal(first[0].token, "1");
  assert.equal(second[0].token, "2");
}

// --- findFile ---

{
  const files = [{ id: "a", name: "a.png" }, { id: "b", name: "b.png" }];
  assert.equal(findFile(files, "b").name, "b.png");
  assert.equal(findFile(files, "missing"), null);
  assert.equal(findFile(null, "a"), null);
  assert.equal(findFile([], "a"), null);
}

// --- formatSize ---

assert.equal(formatSize(0), "0 B");
assert.equal(formatSize(512), "512 B");
assert.equal(formatSize(2048), "2.0 KB");
assert.equal(formatSize(1024 * 1024), "1.0 MB");

// --- statusLabel ---

assert.match(statusLabel("connected", "windows"), /Windows/);
assert.match(statusLabel("connected", "darwin"), /macOS/);
assert.match(statusLabel("pending", "darwin"), /等待确认/);
assert.match(statusLabel("denied", "darwin"), /已拒绝/);
assert.match(statusLabel("key-mismatch", "darwin"), /密钥不匹配/);
assert.match(statusLabel("offline", "windows"), /离线/);

console.log("frontend tests passed");
