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
// The record renderer lives in its own module so the showcase page can use
// the same code. Tests that look for it read this instead.
const recordSrc = readFileSync(join(distDir, "record.js"), "utf8");
const css = readFileSync(join(distDir, "style.css"), "utf8");
const html = readFileSync(join(distDir, "index.html"), "utf8");

// Pull the pure functions out of the module. They are declared as top-level
// function expressions, so they can be evaluated in isolation.
function extract(name, from = source, file = "main.js") {
  // The function may be exported from its module.
  const re = new RegExp(`^(?:export )?function ${name}\\([^)]*\\)\\s*\\{[\\s\\S]*?\\n\\}`, "m");
  const m = from.match(re);
  if (!m) throw new Error(`could not find ${name} in ${file}`);
  // Drop the export keyword: the extracted text is evaluated as a plain
  // function body.
  return m[0].replace(/^export /, "");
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
  assert.match(recordSrc, /if \(rec\.kind === "delete"\)/);
  assert.match(recordSrc, /删除了一条记录/);
  assert.match(css, /\.record-tombstone/);
}

// --- your own records sit on the right, with no name ---

{
  // The side a record is on says whose it is, so your own records carry no
  // name label. They are marked so the stylesheet can put them on the right,
  // and their time sits beside the bubble rather than inside it.
  assert.match(source, /mineOf: \(r\) => r\.origin === state\.status\?\.nodeId/);
  assert.match(recordSrc, /if \(mine\) wrap\.classList\.add\("record-mine"\);/);
  assert.match(recordSrc, /if \(!mine\) \{/);
  assert.match(css, /\.record-mine \{/);
  assert.match(css, /align-self: flex-end/);
  assert.match(css, /\.record-mine \.record-meta \{\s*order: -1;/);

  // Run the renderer against a fake DOM: the time lives in the meta line,
  // which is a sibling of the bubble, so on your own records it sits beside
  // the bubble instead of above it.
  const parts = extract("renderRecord", recordSrc, "record.js");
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
    "document",
    `${parts}\n return renderRecord;`
  );
  const render = scope({ createElement: fake });
  const ctx = {
    mineOf: (r) => r.origin === "me",
    nameOf: (o) => (o === "other" ? "同事" : o),
    formatTime: () => "10:00",
    formatSize: () => "1 KB",
    copyText: () => {},
    deleteRecord: () => {},
    revealFile: () => {},
    open: () => {},
  };

  // The meta line is the first child, the bubble the second, and the time
  // is in the meta line, not in the bubble.
  const partsOf = (rec) => {
    const out = render(rec, ctx);
    const meta = out.children.find((c) => /record-meta/.test(c.className));
    const bubble = out.children.find((c) => /record-bubble/.test(c.className));
    return {
      className: out.className,
      meta: meta ? meta.children.map((c) => c.textContent) : null,
      bubbleHasTime: bubble
        ? bubble.children.some((c) => /record-time/.test(c.className || ""))
        : null,
    };
  };

  // Mine: on the right, no name, time outside the bubble, even for a
  // tombstone.
  for (const kind of ["text", "delete"]) {
    const p = partsOf({ id: "me:1", origin: "me", kind, at: 0, body: "me:1" });
    assert.match(p.className, /record-mine/, `a ${kind} of mine is not on the right`);
    assert.deepEqual(p.meta, ["10:00"]);
    assert.equal(p.bubbleHasTime, false, `the time is inside the bubble on my ${kind}`);
  }

  // Theirs: on the left, with a name, time in the meta line above.
  const theirs = partsOf({ id: "other:1", origin: "other", kind: "text", at: 0, body: "x" });
  assert.doesNotMatch(theirs.className, /record-mine/);
  assert.deepEqual(theirs.meta, ["同事", "10:00"]);
  assert.equal(theirs.bubbleHasTime, false);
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

// --- the showcase page draws with the real renderer ---

{
  const showcase = readFileSync(join(distDir, "showcase.html"), "utf8");
  // It must use the same renderer and stylesheet as the window, or it will
  // drift and stop being a useful preview.
  assert.match(showcase, /from "\.\/record\.js"/);
  assert.match(showcase, /href="style\.css"/);
  assert.match(showcase, /renderRecord\(rec, ctx\)/);
  // Every record shape the window can show has a section.
  for (const id of ["log-basic", "log-text", "log-image", "log-file", "log-delete", "log-run"]) {
    assert.match(showcase, new RegExp(`id="${id}"`), `the showcase has no ${id} section`);
  }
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
