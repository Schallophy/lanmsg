// Frontend tests.
//
// The frontend is plain ES modules with no build step, so the functions under
// test are extracted from main.js and evaluated here.

import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";
import assert from "node:assert/strict";

const here = dirname(fileURLToPath(import.meta.url));
const distDir = join(here, "..", "..", "cmd", "lanmsg", "frontend", "dist");
const source = readFileSync(join(distDir, "main.js"), "utf8");
const css = readFileSync(join(distDir, "style.css"), "utf8");
const html = readFileSync(join(distDir, "index.html"), "utf8");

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

// --- formatSize ---

{
  const parts = extract("formatSize");
  const scope = new Function(`${parts}\n return formatSize;`)();
  assert.equal(scope(0), "0 B");
  assert.equal(scope(512), "512 B");
  assert.equal(scope(2048), "2.0 KB");
  assert.equal(scope(1024 * 1024), "1.0 MB");
  assert.equal(scope(1024 * 1024 * 1024), "1.0 GB");
}

// --- formatTime ---

{
  const parts = extract("formatTime");
  const scope = new Function(`${parts}\n return formatTime;`)();
  assert.equal(scope(0), "");
  const out = scope(Date.now());
  assert.match(out, /\d/);
}

// --- nodeName ---

{
  const parts = extract("nodeName");
  const scope = new Function(
    "state",
    `${parts}
     return nodeName;`
  );
  const fn = scope({ status: { nodeId: "me" }, peers: [{ id: "other", name: "Win-Dev" }] });
  assert.equal(fn("other"), "Win-Dev");
  assert.equal(fn("unknown"), "unknown");
}

// --- visibleRecords ---

{
  const parts = extract("visibleRecords");
  const scope = new Function(
    "state",
    `${parts}
     return visibleRecords;`
  );
  const records = [
    { origin: "a", kind: "text" },
    { origin: "b", kind: "image" },
    { origin: "a", kind: "file" },
  ];

  // No filter: everything.
  let fn = scope({ activePeerId: null, activeKind: null, records });
  assert.equal(fn().length, 3);

  // By node.
  fn = scope({ activePeerId: "a", activeKind: null, records });
  assert.equal(fn().length, 2);

  // By kind.
  fn = scope({ activePeerId: null, activeKind: "image", records });
  assert.equal(fn().length, 1);

  // Both.
  fn = scope({ activePeerId: "a", activeKind: "file", records });
  assert.equal(fn().length, 1);

  // A combination that matches nothing.
  fn = scope({ activePeerId: "b", activeKind: "text", records });
  assert.equal(fn().length, 0);
}

// --- the log has no private conversations ---

{
  // Writing must not take a peer: every node sees every record.
  assert.doesNotMatch(source, /sendText:\s*\([^)]*peer/i);
  assert.match(source, /sendText:\s*\(text\)/);
}

// --- the composer has no buttons for pasting ---

{
  assert.doesNotMatch(html, /btn-clip-text/);
  assert.doesNotMatch(html, /btn-clip-image/);
  assert.doesNotMatch(html, /btn-file/);
}

// --- the layout has the filters and the capacity view ---

{
  assert.match(html, /id="peer-list"/);
  assert.match(html, /id="kind-list"/);
  assert.match(html, /id="capacity"/);
  assert.match(css, /\.capacity-total/);
  assert.match(css, /\.filter-item/);
}

// --- a deleted message is gone, not a placeholder ---

{
  // Deleting removes the message from the timeline entirely: no "已删除"
  // row left behind.
  assert.match(source, /if \(r\.deleted\) return false;/);
  // The toast that says the deletion happened stays; the row in the log
  // does not.
  assert.doesNotMatch(source, /gone-note/);
  assert.doesNotMatch(css, /\.record-gone/);

  // A tombstone's own row is bookkeeping and stays hidden unless the delete
  // filter is what was asked for.
  assert.match(source, /if \(!state\.activeKind && r\.kind === "delete"\) return false;/);
  assert.match(source, /if \(rec\.kind === "delete"\)/);
  assert.match(source, /删除了一条记录/);
  assert.match(css, /\.record-tombstone/);
}

// --- your own records sit on the right, with no name ---

{
  // The side a record is on says whose it is, so your own records carry no
  // name label. They are marked so the stylesheet can put them on the right.
  assert.match(source, /const mine = rec\.origin === state\.status\?\.nodeId;/);
  assert.match(source, /if \(mine\) wrap\.classList\.add\("record-mine"\);/);
  assert.match(source, /if \(!mine\) \{/);
  assert.match(css, /\.record-mine \{/);
  assert.match(css, /align-self: flex-end/);

  // Run the renderer against a fake DOM: your own records, tombstones
  // included, carry only the time; the other side carries a name.
  const parts = extract("renderRecord");
  const fake = (tag) => {
    const e = {
      tagName: tag, className: "", children: [], textContent: "", title: "",
      classList: { add: (c) => { e.className += (e.className ? " " : "") + c; } },
      appendChild(c) { e.children.push(c); return c; },
      get childNodes() { return e.children; },
    };
    return e;
  };
  const scope = new Function(
    "document", "state", "nodeName", "formatTime", "formatSize",
    "copyText", "deleteRecord", "revealFile", "window",
    `${parts}\n return renderRecord;`
  );
  const render = scope(
    { createElement: fake },
    { status: { nodeId: "me" }, peers: [{ id: "other", name: "同事" }] },
    (o) => (o === "other" ? "同事" : o),
    () => "10:00", () => "1 KB",
    () => {}, () => {}, () => {}, { open() {} }
  );

  const headOf = (rec) => render(rec).children[0].children.map((c) => c.textContent);

  // Mine: on the right, no name, even when it is a tombstone.
  for (const kind of ["text", "delete"]) {
    const out = render({ id: "me:1", origin: "me", kind, at: 0, body: "me:1" });
    assert.match(out.className, /record-mine/, `a ${kind} of mine is not on the right`);
    assert.deepEqual(headOf({ id: "me:1", origin: "me", kind, at: 0, body: "me:1" }), ["10:00"]);
  }

  // Theirs: on the left, with a name.
  const theirClass = render({ id: "other:1", origin: "other", kind: "text", at: 0, body: "x" }).className;
  assert.doesNotMatch(theirClass, /record-mine/);
  assert.deepEqual(headOf({ id: "other:1", origin: "other", kind: "text", at: 0, body: "x" }), ["同事", "10:00"]);
}

// --- the theme rules still hold ---

{
  assert.match(css, /:root\[data-theme="light"\]/);
  assert.match(css, /:root\[data-theme="dark"\]/);
  const mediaAt = css.indexOf("@media (prefers-color-scheme: dark)");
  const lightAt = css.indexOf(':root[data-theme="light"]');
  assert.ok(mediaAt > -1, "the media query is missing");
  assert.ok(lightAt > mediaAt, "the light block must come after the media query");
}

console.log("frontend tests passed");

// --- pairing ---

{
  // A node with no secret asks a discovered node for its invite code.
  assert.match(source, /PairWith/);
  assert.match(source, /pairWith: \(peerId\)/);
  assert.match(source, /peer\.status === "pairable"/);
  assert.match(css, /\.peer-dot\.pairable/);
  // Keys are automatic now: the status line says whether other machines are
  // connected, not which key is in use.
  assert.match(source, /等待其他机器/);
  assert.doesNotMatch(source, /密钥 \$\{s\.fingerprint\}/);
}

// --- a long log says it is cut off, and reading is not interrupted ---

{
  // The window asks for a bounded number of records and says so when it
  // hits the bound.
  assert.match(source, /const RECORD_LIMIT = \d+;/);
  assert.match(source, /只显示最近 \$\{RECORD_LIMIT\} 条/);
  assert.match(css, /\.log-note/);

  // A new record must not drag the reader to the bottom while they are
  // reading history.
  assert.match(source, /nearBottom/);
  assert.match(source, /if \(nearBottom\) \{/);
}

// --- manual connect, for when mDNS is blocked ---

{
  assert.match(html, /id="manual-addr"/);
  assert.match(html, /id="btn-manual-connect"/);
  assert.match(source, /connectTo: \(address\)/);
  assert.match(source, /connectToPair: \(address\)/);
  assert.match(source, /forgetPeer/);
}
