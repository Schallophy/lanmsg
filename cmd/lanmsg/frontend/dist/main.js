// lanmsg frontend.
//
// The UI shows one shared log: every record from every node, in one
// timeline. The left column filters it; the right column is the log.
//
// Transient feedback goes to a toast rather than into the layout, so nothing
// shifts when a record arrives.

import { Call, Events } from "/wails/runtime.js";

// The bound service is registered under the package path of its Go package.
// A main package reports its path as "main".
const SVC = "main.Service";

// THEME_KEY holds the theme the user picked: "system", "light" or "dark".
const THEME_KEY = "lanmsg.theme";

// RECORD_LIMIT is how many records the window asks for. The log keeps
// everything; this only bounds what is drawn.
const RECORD_LIMIT = 1000;

const state = {
  peers: [],
  records: [],
  activePeerId: null, // null means every node
  activeKind: null, // null means every kind
  pendingApproval: null,
  status: null,
  capacity: null,
};

const el = {
  peerList: document.getElementById("peer-list"),
  kindList: document.getElementById("kind-list"),
  messages: document.getElementById("messages"),
  emptyState: document.getElementById("empty-state"),
  input: document.getElementById("input"),
  sendBtn: document.getElementById("send-btn"),
  chatPeerName: document.getElementById("chat-peer-name"),
  nodeName: document.getElementById("node-name"),
  nodeMeta: document.getElementById("node-meta"),
  statusDot: document.getElementById("status-dot"),
  statusText: document.getElementById("status-text"),
  toastHost: document.getElementById("toast-host"),
  autocopy: document.getElementById("autocopy-toggle"),
  attachPreview: document.getElementById("attach-preview"),
  capacity: document.getElementById("capacity"),
  settingsDialog: document.getElementById("settings-dialog"),
  approvalDialog: document.getElementById("approval-dialog"),
  approvalText: document.getElementById("approval-text"),
  nameInput: document.getElementById("name-input"),
  inviteOut: document.getElementById("invite-out"),
  inviteIn: document.getElementById("invite-in"),
  fingerprintText: document.getElementById("fingerprint-text"),
  versionText: document.getElementById("version-text"),
  filePicker: document.getElementById("file-picker"),
  manualAddr: document.getElementById("manual-addr"),
};

// ---------- backend calls ----------

const api = {
  status: () => Call.ByName(`${SVC}.Status`),
  peers: () => Call.ByName(`${SVC}.Peers`),
  records: (limit) => Call.ByName(`${SVC}.Records`, limit),
  sendText: (text) => Call.ByName(`${SVC}.SendText`, text),
  sendImage: (path) => Call.ByName(`${SVC}.SendImage`, path),
  sendFile: (path) => Call.ByName(`${SVC}.SendFile`, path),
  sendImageDataUrl: (dataUrl) => Call.ByName(`${SVC}.SendImageDataUrl`, dataUrl),
  sendFileDataUrl: (name, dataUrl) =>
    Call.ByName(`${SVC}.SendFileDataUrl`, name, dataUrl),
  deleteRecord: (id) => Call.ByName(`${SVC}.DeleteRecord`, id),
  copyText: (text) => Call.ByName(`${SVC}.CopyText`, text),
  copyFile: (path) => Call.ByName(`${SVC}.CopyFile`, path),
  revealFile: (path) => Call.ByName(`${SVC}.RevealFile`, path),
  setAutoCopy: (on) => Call.ByName(`${SVC}.SetAutoCopy`, on),
  setName: (name) => Call.ByName(`${SVC}.SetName`, name),
  generateInvite: () => Call.ByName(`${SVC}.GenerateInvite`),
  setInvite: (code) => Call.ByName(`${SVC}.SetInvite`, code),
  setTheme: (theme) => Call.ByName(`${SVC}.SetTheme`, theme),
  pairWith: (peerId) => Call.ByName(`${SVC}.PairWith`, peerId),
  connectTo: (address) => Call.ByName(`${SVC}.ConnectTo`, address),
  connectToPair: (address) => Call.ByName(`${SVC}.ConnectToPair`, address),
  forgetPeer: (peerId) => Call.ByName(`${SVC}.ForgetPeer`, peerId),
  capacity: () => Call.ByName(`${SVC}.Capacity`),
  collectOrphans: () => Call.ByName(`${SVC}.CollectOrphans`),
  approvePeer: (peerId, allow) =>
    Call.ByName(`${SVC}.ApprovePeer`, peerId, allow),
};

// ---------- theme ----------

// applyTheme sets the theme on the document.
//
// "system" removes the attribute, so the CSS media query decides. An
// explicit choice overrides it.
function applyTheme(theme) {
  if (theme === "system" || !theme) {
    document.documentElement.removeAttribute("data-theme");
  } else {
    document.documentElement.setAttribute("data-theme", theme);
  }
  for (const btn of document.querySelectorAll(".theme-btn")) {
    btn.classList.toggle("active", btn.dataset.themeValue === (theme || "system"));
  }
}

// loadTheme restores the saved theme and applies it.
function loadTheme() {
  let theme = "system";
  try {
    theme = localStorage.getItem(THEME_KEY) || "system";
  } catch (err) {
    // Storage may be unavailable; the system theme still applies.
  }
  applyTheme(theme);
}

// saveTheme stores the theme and applies it.
function saveTheme(theme) {
  try {
    localStorage.setItem(THEME_KEY, theme);
  } catch (err) {
    // Storage may be unavailable; the theme still applies for this session.
  }
  applyTheme(theme);
  // Let the backend paint the native window in the same colour.
  if (window.go && window.go.main) {
    api.setTheme(theme).catch(() => {});
  }
}

// ---------- helpers ----------

function toast(text, kind) {
  const node = document.createElement("div");
  node.className = kind === "error" ? "toast error" : "toast";
  node.textContent = text;
  el.toastHost.appendChild(node);
  setTimeout(() => node.remove(), 3200);
}

function formatSize(bytes) {
  if (!bytes) return "0 B";
  const units = ["B", "KB", "MB", "GB"];
  let i = 0;
  let n = bytes;
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024;
    i++;
  }
  return `${n.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
}

function formatTime(ms) {
  if (!ms) return "";
  const d = new Date(ms);
  const now = new Date();
  const sameDay =
    d.getFullYear() === now.getFullYear() &&
    d.getMonth() === now.getMonth() &&
    d.getDate() === now.getDate();
  const time = d.toLocaleTimeString("zh-CN", {
    hour: "2-digit",
    minute: "2-digit",
  });
  return sameDay ? time : d.toLocaleDateString("zh-CN") + " " + time;
}

function errorText(err) {
  if (!err) return "未知错误";
  if (typeof err === "string") return err;
  if (err.message) return err.message;
  return String(err);
}

// ---------- rendering ----------

function nodeName(origin) {
  if (origin === state.status?.nodeId) return "本机";
  const peer = state.peers.find((p) => p.id === origin);
  return peer ? peer.name || origin : origin;
}

function renderPeers() {
  el.peerList.innerHTML = "";

  // Every node.
  const all = document.createElement("div");
  all.className = "filter-item" + (state.activePeerId === null ? " active" : "");
  const allDot = document.createElement("span");
  allDot.className = "filter-dot";
  const allName = document.createElement("span");
  allName.textContent = "全部节点";
  all.appendChild(allDot);
  all.appendChild(allName);
  all.onclick = () => {
    state.activePeerId = null;
    renderPeers();
    renderMessages();
  };
  el.peerList.appendChild(all);

  for (const peer of state.peers) {
    const row = document.createElement("div");
    row.className = "filter-item" + (state.activePeerId === peer.id ? " active" : "");
    const dot = document.createElement("span");
    dot.className = "peer-dot " + peer.status;
    const name = document.createElement("span");
    name.className = "filter-name";
    name.textContent = peer.name || peer.id;
    row.appendChild(dot);
    row.appendChild(name);
    row.onclick = () => {
      // A pairable node is not something to filter by: picking it asks it
      // for its secret.
      if (peer.status === "pairable") {
        pairWith(peer);
        return;
      }
      state.activePeerId = peer.id;
      renderPeers();
      renderMessages();
    };
    row.oncontextmenu = (e) => {
      e.preventDefault();
      forgetPeer(peer);
    };
    row.title = "右键移除";
    el.peerList.appendChild(row);
  }
}

async function forgetPeer(peer) {
  const name = peer.name || peer.id;
  if (!confirm(`移除 ${name}？`)) return;
  try {
    await api.forgetPeer(peer.id);
    if (state.activePeerId === peer.id) state.activePeerId = null;
    await refreshPeers();
    await refreshRecords();
    toast("已移除");
  } catch (err) {
    toast(errorText(err), "error");
  }
}

async function pairWith(peer) {
  try {
    toast(`正在与 ${peer.name || peer.id} 配对…`);
    await api.pairWith(peer.id);
    await refreshStatus();
    await refreshPeers();
    toast("已配对，正在连接");
  } catch (err) {
    toast(errorText(err), "error");
  }
}

function renderKinds() {
  el.kindList.innerHTML = "";
  const kinds = [
    { key: null, label: "全部类型" },
    { key: "text", label: "文字" },
    { key: "image", label: "图片" },
    { key: "file", label: "文件" },
    { key: "delete", label: "删除" },
  ];
  for (const k of kinds) {
    const row = document.createElement("div");
    row.className = "filter-item" + (state.activeKind === k.key ? " active" : "");
    const name = document.createElement("span");
    name.className = "filter-name";
    name.textContent = k.label;
    row.appendChild(name);
    row.onclick = () => {
      state.activeKind = k.key;
      renderKinds();
      renderMessages();
    };
    el.kindList.appendChild(row);
  }
}

function visibleRecords() {
  return state.records.filter((r) => {
    if (state.activePeerId && r.origin !== state.activePeerId) return false;
    if (state.activeKind && r.kind !== state.activeKind) return false;
    // Tombstones are bookkeeping: a deleted record already says it is gone,
    // so they stay out of the log unless they are what you asked for.
    if (!state.activeKind && r.kind === "delete") return false;
    return true;
  });
}

function renderMessages() {
  // Remember where the reader was, so that a record arriving does not throw
  // them back to the bottom while they are reading history.
  const nearBottom =
    el.messages.scrollHeight - el.messages.scrollTop - el.messages.clientHeight < 40;

  el.messages.innerHTML = "";
  const records = visibleRecords();

  if (!records.length) {
    const empty = document.createElement("div");
    empty.className = "empty-state";
    empty.textContent = state.records.length ? "没有符合条件的记录" : "还没有记录";
    el.messages.appendChild(empty);
    return;
  }

  // The log is fetched with a limit, so say so rather than quietly hiding
  // the beginning.
  if (state.records.length >= RECORD_LIMIT) {
    const note = document.createElement("div");
    note.className = "log-note";
    note.textContent = `只显示最近 ${RECORD_LIMIT} 条`;
    el.messages.appendChild(note);
  }

  for (const rec of records) {
    el.messages.appendChild(renderRecord(rec));
  }
  if (nearBottom) {
    el.messages.scrollTop = el.messages.scrollHeight;
  }
}

function renderRecord(rec) {
  const wrap = document.createElement("div");
  wrap.className = "record";
  if (rec.kind === "delete") wrap.classList.add("record-tombstone");
  if (rec.deleted) wrap.classList.add("record-gone");

  const head = document.createElement("div");
  head.className = "record-head";

  const who = document.createElement("span");
  who.className = "record-who";
  who.textContent = nodeName(rec.origin);

  const time = document.createElement("span");
  time.className = "record-time";
  time.textContent = formatTime(rec.at);

  head.appendChild(who);
  head.appendChild(time);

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
  } else if (rec.deleted) {
    const text = document.createElement("span");
    text.className = "gone-note";
    text.textContent = "已删除";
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
    size.textContent = formatSize(file.size);
    body.appendChild(icon);
    body.appendChild(name);
    body.appendChild(size);
    body.onclick = () => revealFile(file.path);
  } else {
    const text = document.createElement("span");
    text.textContent = rec.body;
    body.appendChild(text);
    for (const file of rec.files || []) {
      if (file.imageUrl) {
        const img = document.createElement("img");
        img.src = file.imageUrl;
        img.onclick = () => window.open(file.imageUrl, "_blank");
        body.appendChild(img);
      }
    }
  }

  const toolbar = document.createElement("div");
  toolbar.className = "record-toolbar";

  // Nothing to copy from a tombstone or from a record whose content is gone.
  if (rec.kind !== "delete" && !rec.deleted) {
    const copyBtn = document.createElement("button");
    copyBtn.className = "msg-tool";
    copyBtn.textContent = "复制";
    copyBtn.onclick = () => copyText(rec.body);
    toolbar.appendChild(copyBtn);
  }

  if (rec.origin === state.status?.nodeId && !rec.deleted && rec.kind !== "delete") {
    const delBtn = document.createElement("button");
    delBtn.className = "msg-tool";
    delBtn.textContent = "删除";
    delBtn.onclick = () => deleteRecord(rec.id);
    toolbar.appendChild(delBtn);
  }

  wrap.appendChild(head);
  wrap.appendChild(body);
  if (toolbar.childNodes.length) wrap.appendChild(toolbar);
  return wrap;
}

function renderStatus() {
  const s = state.status;
  if (!s) return;
  el.nodeName.textContent = s.nodeName || "本机";
  el.nodeMeta.textContent = s.publicFingerprint
    ? `指纹 ${s.publicFingerprint}`
    : "";
  el.autocopy.checked = !!s.autoCopy;

  if (!s.hasSecret) {
    el.statusDot.className = "status-dot warn";
    el.statusText.textContent = "点一个节点配对";
  } else {
    el.statusDot.className = "status-dot ok";
    el.statusText.textContent = `密钥 ${s.fingerprint} · 端口 ${s.port}`;
  }

  el.inviteOut.value = s.inviteCode || "";
  el.fingerprintText.textContent = s.publicFingerprint
    ? `本机指纹 ${s.publicFingerprint}`
    : "";
  el.versionText.textContent = s.version ? `版本 ${s.version}` : "";
  if (!el.nameInput.value) el.nameInput.value = s.nodeName || "";
}

function renderCapacity() {
  const c = state.capacity;
  if (!c) return;
  el.capacity.innerHTML = "";

  const total = document.createElement("div");
  total.className = "capacity-total";
  total.textContent = formatSize(c.totalBytes);
  el.capacity.appendChild(total);

  const rows = [
    ["记录", `${c.records} 条 · ${formatSize(c.recordBytes)}`],
    ["附件", `${c.attachments} 个 · ${formatSize(c.attachmentBytes)}`],
    ["墓碑", `${c.tombstones} 条 · ${formatSize(c.tombstoneBytes)}`],
  ];
  // Leftovers only appear when a deletion could not free its bytes, so the
  // row is not worth showing when there are none.
  if (c.orphans > 0) {
    rows.push(["可回收", `${c.orphans} 个 · ${formatSize(c.orphanBytes)}`]);
  }
  for (const [label, value] of rows) {
    const row = document.createElement("div");
    row.className = "capacity-row";
    const l = document.createElement("span");
    l.textContent = label;
    const v = document.createElement("span");
    v.textContent = value;
    row.appendChild(l);
    row.appendChild(v);
    el.capacity.appendChild(row);
  }

  if (c.orphans > 0) {
    const btn = document.createElement("button");
    btn.className = "tool-btn";
    btn.textContent = "清理可回收附件";
    btn.onclick = collectOrphans;
    el.capacity.appendChild(btn);
  }
}

// ---------- actions ----------

async function sendCurrent() {
  const text = el.input.value.trim();
  if (!text) return;
  try {
    await api.sendText(text);
    el.input.value = "";
  } catch (err) {
    toast(errorText(err), "error");
  }
}

async function copyText(text) {
  try {
    await api.copyText(text);
    toast("已复制");
  } catch (err) {
    toast(errorText(err), "error");
  }
}

async function deleteRecord(id) {
  try {
    await api.deleteRecord(id);
    await refreshRecords();
    await refreshCapacity();
    toast("已删除");
  } catch (err) {
    toast(errorText(err), "error");
  }
}

async function revealFile(path) {
  if (!path) return;
  try {
    await api.revealFile(path);
  } catch (err) {
    toast(errorText(err), "error");
  }
}

async function collectOrphans() {
  try {
    await api.collectOrphans();
    toast("已清理");
    await refreshCapacity();
  } catch (err) {
    toast(errorText(err), "error");
  }
}

async function sendImageFile(file) {
  const reader = new FileReader();
  reader.onload = () => sendImageDataUrl(reader.result);
  reader.onerror = () => toast("读取图片失败", "error");
  reader.readAsDataURL(file);
}

// sendFile sends a dropped file as its own record.
//
// The webview cannot hand over a file path, so the file is read here and
// handed to the backend as a data URL.
async function sendFile(file) {
  if (file.size > 200 * 1024 * 1024) {
    toast("文件超过 200 MB 上限", "error");
    return;
  }
  el.attachPreview.textContent = `正在读取：${file.name}`;
  const reader = new FileReader();
  reader.onload = async () => {
    el.attachPreview.textContent = "";
    try {
      await api.sendFileDataUrl(file.name, reader.result);
      toast("文件已发送");
    } catch (err) {
      toast(errorText(err), "error");
    }
  };
  reader.onerror = () => {
    el.attachPreview.textContent = "";
    toast("读取文件失败", "error");
  };
  reader.readAsDataURL(file);
}

async function sendImageDataUrl(dataUrl) {
  try {
    await api.sendImageDataUrl(dataUrl);
    toast("图片已发送");
  } catch (err) {
    toast(errorText(err), "error");
  }
}

// ---------- events ----------

function applyEvent(ev) {
  if (!ev || !ev.type) return;
  switch (ev.type) {
    case "message":
      if (ev.message) {
        state.records.push(ev.message);
        renderMessages();
      }
      break;
    case "peer":
    case "connected":
      refreshPeers();
      break;
    case "notice":
      if (ev.text) toast(ev.text, "error");
      break;
    default:
      break;
  }
}

async function refreshPeers() {
  try {
    state.peers = (await api.peers()) || [];
  } catch (err) {
    return;
  }
  renderPeers();
}

async function refreshRecords() {
  try {
    state.records = (await api.records(RECORD_LIMIT)) || [];
  } catch (err) {
    return;
  }
  renderMessages();
}

async function refreshStatus() {
  try {
    state.status = await api.status();
  } catch (err) {
    return;
  }
  renderStatus();
}

async function refreshCapacity() {
  try {
    state.capacity = await api.capacity();
  } catch (err) {
    return;
  }
  renderCapacity();
}

// ---------- wiring ----------

el.sendBtn.onclick = sendCurrent;

el.input.addEventListener("keydown", (e) => {
  if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
    e.preventDefault();
    sendCurrent();
  }
});

// Paste sends whatever is on the clipboard: an image becomes an inline
// image, a file becomes a file record, text stays in the input.
el.input.addEventListener("paste", async (e) => {
  const items = e.clipboardData && e.clipboardData.items;
  if (!items) return;
  for (const item of items) {
    const file = item.getAsFile();
    if (!file) continue;
    if (item.type && item.type.startsWith("image/")) {
      e.preventDefault();
      await sendImageFile(file);
      return;
    }
    // A pasted file that is not an image is sent as a file record.
    if (item.kind === "file") {
      e.preventDefault();
      await sendFile(file);
      return;
    }
  }
});

// Drop a file to send it.
el.input.addEventListener("dragover", (e) => {
  e.preventDefault();
});
el.input.addEventListener("drop", async (e) => {
  e.preventDefault();
  const files = e.dataTransfer && e.dataTransfer.files;
  if (!files || !files.length) return;
  const file = files[0];
  if (file.type && file.type.startsWith("image/")) {
    await sendImageFile(file);
    return;
  }
  await sendFile(file);
});

el.filePicker.onchange = () => {
  const file = el.filePicker.files && el.filePicker.files[0];
  el.filePicker.value = "";
  if (file) sendFile(file);
};

el.autocopy.onchange = async () => {
  try {
    await api.setAutoCopy(el.autocopy.checked);
  } catch (err) {
    toast(errorText(err), "error");
  }
};

document.getElementById("settings-btn").onclick = () => {
  el.settingsDialog.showModal();
};
document.getElementById("settings-close").onclick = () => el.settingsDialog.close();

for (const btn of document.querySelectorAll(".theme-btn")) {
  btn.onclick = () => saveTheme(btn.dataset.themeValue);
}

el.nameInput.onchange = async () => {
  await api.setName(el.nameInput.value);
  refreshStatus();
};

document.getElementById("btn-copy-invite").onclick = async () => {
  const code = el.inviteOut.value;
  if (!code) {
    toast("还没有密钥", "error");
    return;
  }
  await api.copyText(code);
  toast("邀请码已复制");
};

document.getElementById("btn-new-invite").onclick = async () => {
  try {
    const code = await api.generateInvite();
    el.inviteOut.value = code;
    await refreshStatus();
    toast("已生成新密钥");
  } catch (err) {
    toast(errorText(err), "error");
  }
};

document.getElementById("btn-apply-invite").onclick = async () => {
  const code = el.inviteIn.value.trim();
  if (!code) {
    toast("请粘贴邀请码", "error");
    return;
  }
  try {
    await api.setInvite(code);
    el.inviteIn.value = "";
    await refreshStatus();
    toast("密钥已更新");
  } catch (err) {
    toast(errorText(err), "error");
  }
};

document.getElementById("btn-manual-connect").onclick = async () => {
  const address = el.manualAddr.value.trim();
  if (!address) {
    toast("请填写地址", "error");
    return;
  }
  try {
    // A node with no secret has to ask for one rather than connect.
    if (state.status && !state.status.hasSecret) {
      await api.connectToPair(address);
      toast("已配对，正在连接");
    } else {
      await api.connectTo(address);
      toast("已连接");
    }
    el.manualAddr.value = "";
    await refreshStatus();
    await refreshPeers();
    await refreshRecords();
  } catch (err) {
    toast(errorText(err), "error");
  }
};

document.getElementById("approval-allow").onclick = () => resolveApproval(true);
document.getElementById("approval-deny").onclick = () => resolveApproval(false);

function resolveApproval(allow) {
  if (!state.pendingApproval) return;
  const peerId = state.pendingApproval.id;
  state.pendingApproval = null;
  el.approvalDialog.close();
  api.approvePeer(peerId, allow);
}

// The backend asks the frontend when an unknown node wants to connect.
Events.On("lanmsg:approval", (e) => {
  const data = e && e.data ? e.data : e;
  state.pendingApproval = data;
  el.approvalText.textContent = `${data.name || data.id} 想向本机发送消息。`;
  el.approvalDialog.showModal();
});

// Business events.
Events.On("lanmsg:event", (e) => {
  const data = e && e.data ? e.data : e;
  applyEvent(data);
});

// ---------- startup ----------

(async function init() {
  loadTheme();
  renderPeers();
  renderKinds();
  await refreshStatus();
  await refreshRecords();
  await refreshPeers();
  await refreshCapacity();
  setInterval(refreshPeers, 3000);
  setInterval(refreshCapacity, 10000);
})();
