// Theme tests.
//
// The theme is chosen in three ways: follow the system, force light, force
// dark. The rules live in style.css and in the applyTheme function, and
// they have to agree.

import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";
import assert from "node:assert/strict";

const here = dirname(fileURLToPath(import.meta.url));
const distDir = join(here, "..", "..", "cmd", "lanmsg", "frontend", "dist");
const source = readFileSync(join(distDir, "main.js"), "utf8");
const css = readFileSync(join(distDir, "style.css"), "utf8");
const html = readFileSync(join(distDir, "index.html"), "utf8");

// Extract applyTheme and its helpers.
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

// A fake document that records what applyTheme does.
function makeDoc() {
  const attrs = {};
  return {
    documentElement: {
      attrs,
      setAttribute(k, v) {
        attrs[k] = v;
      },
      removeAttribute(k) {
        delete attrs[k];
      },
      getAttribute(k) {
        return attrs[k] ?? null;
      },
    },
    _buttons: [],
    querySelectorAll(sel) {
      return this._buttons;
    },
  };
}

// Build the scope the functions run in.
//
// The extracted code refers to the global `document`, so it is passed in as
// a parameter that shadows it.
function buildScope(doc) {
  const parts = [extractConst("THEME_KEY"), extract("applyTheme")].join("\n");
  const scope = {};
  const fn = new Function(
    "document",
    `${parts}
     globalThis.__scope = { applyTheme, THEME_KEY };`
  );
  fn(doc);
  Object.assign(scope, globalThis.__scope);
  return scope;
}

// --- the theme key ---

{
  const scope = buildScope(makeDoc());
  assert.equal(scope.THEME_KEY, "lanmsg.theme");
}

// --- applyTheme ---

{
  // "system" removes the attribute so the media query decides.
  const doc = makeDoc();
  const scope = buildScope(doc);
  scope.applyTheme("system");
  assert.equal(doc.documentElement.getAttribute("data-theme"), null);
}

{
  // An explicit choice sets the attribute.
  const doc = makeDoc();
  const scope = buildScope(doc);
  scope.applyTheme("light");
  assert.equal(doc.documentElement.getAttribute("data-theme"), "light");

  scope.applyTheme("dark");
  assert.equal(doc.documentElement.getAttribute("data-theme"), "dark");
}

{
  // An empty value means "system".
  const doc = makeDoc();
  const scope = buildScope(doc);
  scope.applyTheme("");
  assert.equal(doc.documentElement.getAttribute("data-theme"), null);
}

// --- the CSS has to agree with the attribute ---

{
  // The light palette must be reachable through the attribute.
  assert.match(css, /:root\[data-theme="light"\]/);
  // And the dark one.
  assert.match(css, /:root\[data-theme="dark"\]/);
  // The system rule must leave an explicit light choice alone.
  assert.match(css, /:root:not\(\[data-theme="light"\]\)/);
}

// The light block must come after the media query, otherwise it loses the
// cascade.
{
  const mediaAt = css.indexOf("@media (prefers-color-scheme: dark)");
  const lightAt = css.indexOf(':root[data-theme="light"]');
  assert.ok(mediaAt > -1, "the media query is missing");
  assert.ok(lightAt > mediaAt, "the light block must come after the media query");
}

// The colours must be defined in all three places, so that switching the
// theme cannot leave one behind. The font stack does not change with the
// theme, so it only has to be in the root.
{
  function varsIn(block) {
    const m = css.slice(block).match(/--[a-z-]+(?=\s*:)/g);
    return new Set(m || []);
  }
  const lightBlock = css.indexOf(':root[data-theme="light"]');
  const darkBlock = css.indexOf(':root[data-theme="dark"]');
  const rootBlock = 0;

  const light = varsIn(lightBlock);
  const dark = varsIn(darkBlock);
  const root = varsIn(rootBlock);

  for (const v of root) {
    if (v === "--mono") continue; // the font stack is the same in both.
    assert.ok(light.has(v), `the light palette is missing ${v}`);
    assert.ok(dark.has(v), `the dark palette is missing ${v}`);
  }
}

// --- the inline script applies the theme before the first paint ---

{
  assert.match(html, /localStorage\.getItem\("lanmsg\.theme"\)/);
  assert.match(html, /setAttribute\("data-theme", t\)/);
  // It must come before the stylesheet so the attribute is set when the
  // first paint happens.
  const scriptAt = html.indexOf("lanmsg.theme");
  const cssAt = html.indexOf('rel="stylesheet"');
  assert.ok(scriptAt > -1, "the inline theme script is missing");
  assert.ok(scriptAt < cssAt, "the theme script must come before the stylesheet");
}

// --- the theme picker exists ---

{
  assert.match(html, /data-theme-value="system"/);
  assert.match(html, /data-theme-value="light"/);
  assert.match(html, /data-theme-value="dark"/);
}

// --- the removed composer buttons must be gone ---

{
  assert.doesNotMatch(html, /btn-clip-text/);
  assert.doesNotMatch(html, /btn-clip-image/);
  assert.doesNotMatch(html, /btn-file/);
  assert.doesNotMatch(html, /file-picker/);
}

console.log("theme tests passed");
