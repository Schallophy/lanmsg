// Record rendering.
//
// This is a plain module with no Wails import, so a browser can load it on
// its own. The window and the showcase page both draw through it, which is
// the point: what the showcase shows is what the window shows.
//
// Everything the renderer cannot know on its own — who is looking, what to
// call a node, what the buttons do — comes in through `ctx`.

// renderRecord builds one row of the timeline.
//
// ctx:
//   mineOf(rec)   -> whether the record was written by the reader
//   nameOf(id)    -> what to call a node
//   formatTime(ms)
//   formatSize(bytes)
//   copyText(text)
//   deleteRecord(id)
//   revealFile(path)
//   open(url)
export function renderRecord(rec, ctx) {
  // Your own records sit on the right, with the time beside the bubble
  // rather than inside it. Which side a record is on says whose it is, so
  // yours carry no name.
  const mine = ctx.mineOf(rec);

  const wrap = document.createElement("div");
  wrap.className = "record";
  if (mine) wrap.classList.add("record-mine");
  if (rec.kind === "delete") wrap.classList.add("record-tombstone");

  // The meta line holds the name (the far side only) and the time. On your
  // own records it sits beside the bubble instead of above it.
  const meta = document.createElement("div");
  meta.className = "record-meta";

  // A tombstone is a note about something gone, and it sits on its owner's
  // side like everything else. Only the other side needs a name.
  if (!mine) {
    const who = document.createElement("span");
    who.className = "record-who";
    who.textContent = ctx.nameOf(rec.origin);
    meta.appendChild(who);
  }

  const time = document.createElement("span");
  time.className = "record-time";
  time.textContent = ctx.formatTime(rec.at);
  meta.appendChild(time);

  const bubble = document.createElement("div");
  bubble.className = "record-bubble";

  const body = document.createElement("div");
  body.className = "record-body";

  if (rec.kind === "delete") {
    // A tombstone has no content of its own: it says what it removed. The
    // record id is kept as a tooltip; it means nothing to a person.
    const text = document.createElement("span");
    text.className = "tombstone-note";
    text.textContent = "删除了一条记录";
    text.title = rec.body;
    body.appendChild(text);
  } else if (rec.kind === "file") {
    const file = (rec.files && rec.files[0]) || {};
    const icon = document.createElement("span");
    icon.className = "file-icon";
    icon.textContent = "📎";
    const name = document.createElement("span");
    name.className = "file-name";
    name.textContent = file.name || rec.body;
    const size = document.createElement("span");
    size.className = "file-size";
    size.textContent = ctx.formatSize(file.size);
    body.appendChild(icon);
    body.appendChild(name);
    body.appendChild(size);
    body.onclick = () => ctx.revealFile(file.path);
  } else {
    const images = (rec.files || []).filter((f) => f.imageUrl);
    const text = document.createElement("span");
    text.textContent = rec.body;
    body.appendChild(text);
    for (const file of images) {
      const img = document.createElement("img");
      img.src = file.imageUrl;
      img.onclick = () => ctx.open(file.imageUrl);
      body.appendChild(img);
    }
    // Text and images stack; a row would put the caption beside the picture.
    if (images.length) body.classList.add("record-body-stacked");
    // An image with no caption is just the picture.
    if (!rec.body && images.length) text.remove();
  }

  const toolbar = document.createElement("div");
  toolbar.className = "record-toolbar";

  // Nothing to copy from a tombstone.
  if (rec.kind !== "delete") {
    const copyBtn = document.createElement("button");
    copyBtn.className = "msg-tool";
    copyBtn.textContent = "复制";
    copyBtn.onclick = () => ctx.copyText(rec.body);
    toolbar.appendChild(copyBtn);
  }

  if (mine && rec.kind !== "delete") {
    const delBtn = document.createElement("button");
    delBtn.className = "msg-tool";
    delBtn.textContent = "删除";
    delBtn.onclick = () => ctx.deleteRecord(rec.id);
    toolbar.appendChild(delBtn);
  }

  wrap.appendChild(meta);
  bubble.appendChild(body);
  wrap.appendChild(bubble);
  if (toolbar.childNodes.length) wrap.appendChild(toolbar);
  return wrap;
}
