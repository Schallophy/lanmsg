// lanmsg frontend.
//
// The UI is intentionally plain: a peer list on the left, a conversation on
// the right, and a composer that takes text, pasted images and dropped files.
//
// Transient feedback goes to a toast rather than into the layout, so nothing
// shifts when a message arrives.

import { Call, Events } from "/wails/runtime.js";

// The bound service is registered under the package path of its Go package.
// A main package reports its path as "main".
const SVC = "main.Service";

const state = {
  peers: [],
  activePeerId: null,
  messages: [],
  pendingApproval: null,
  status: null,
};

const el = {
  peerList: document.getElementById("peer-list"),
  messages: document.getElementById("messages"),
  emptyState: document.getElementById("empty-state"),
  input: document.getElementById("input"),
  sendBtn: document.getElementById("send-btn"),
  chatPeerName: document.getElementById("chat-peer-name"),
  chatPeerMeta: document.getElementById("chat-peer-meta"),
  nodeName: document.getElementById("node-name"),
  nodeMeta: document.getElementById("node-meta"),
  statusDot: document.getElementById("status-dot"),
  statusText: document.getElementById("status-text"),
  toastHost: document.getElementById("toast-host"),
  autocopy: document.getElementById("autocopy-toggle"),
  attachPreview: document.getElementById("attach-preview"),
  settingsDialog: document.getElementById("settings-dialog"),
  approvalDialog: document.getElementById("approval-dialog"),
  approvalText: document.getElementById("approval-text"),
  nameInput: document.getElementById("name-input"),
  inviteOut: document.getElementById("invite-out"),
  inviteIn: document.getElementById("invite-in"),
  fingerprintText: document.getElementById("fingerprint-text"),
};

// ---------- backend calls ----------

const api = {
  status: () => Call.ByName(`${SVC}.Status`),
  peers: () => Call.ByName(`${SVC}.Peers`),
  messages: (peerId, limit) => Call.ByName(`${SVC}.Messages`, peerId, limit),
  sendText: (peerId, text) => Call.ByName(`${SVC}.SendText`, peerId, text),
  sendImage: (peerId, path) => Call.ByName(`${SVC}.SendImage`, peerId, path),
  sendFile: (peerId, path) => Call.ByName(`${SVC}.SendFile`, peerId, path),
  sendImageDataUrl: (peerId, dataUrl) =>
    Call.ByName(`${SVC}.SendImageDataUrl`, peerId, dataUrl),
  sendFileDataUrl: (peerId, name, dataUrl) =>
    Call.ByName(`${SVC}.SendFileDataUrl`, peerId, name, dataUrl),
  copyText: (text) => Call.ByName(`${SVC}.CopyText`, text),
  copyFile: (path) => Call.ByName(`${SVC}.CopyFile`, path),
  revealFile: (path) => Call.ByName(`${SVC}.RevealFile`, path),
  setAutoCopy: (on) => Call.ByName(`${SVC}.SetAutoCopy`, on),
  setTheme: (theme) => Call.ByName(`${SVC}.SetTheme`, theme),
  setName: (name) => Call.ByName(`${SVC}.SetName`, name),
  generateInvite: () => Call.ByName(`${SVC}.GenerateInvite`),
  setInvite: (code) => Call.ByName(`${SVC}.SetInvite`, code),
  approvePeer: (peerId, allow) =>
    Call.ByName(`${SVC}.ApprovePeer`, peerId, allow),
};

// ---------- theme ----------

// THEME_KEY holds the theme the user picked: "system", "light" or "dark".
const THEME_KEY = "lanmsg.theme";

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

function renderPeers() {
  el.peerList.innerHTML = "";
  if (!state.peers.length) {
    const empty = document.createElement("div");
    empty.className = "peer-sub";
    empty.style.padding = "8px";
    empty.textContent = "正在寻找节点…";
    el.peerList.appendChild(empty);
    return;
  }

  for (const peer of state.peers) {
    const row = document.createElement("div");
    row.className = "peer" + (peer.id === state.activePeerId ? " active" : "");
    row.onclick = () => selectPeer(peer.id);

    const dot = document.createElement("span");
    dot.className = "peer-dot " + peer.status;

    const body = document.createElement("div");
    body.className = "peer-body";

    const name = document.createElement("div");
    name.className = "peer-name";
    name.textContent = peer.name || peer.id;

    const sub = document.createElement("div");
    sub.className = "peer-sub";
    sub.textContent = statusLabel(peer.status, peer.platform);

    body.appendChild(name);
    body.appendChild(sub);
    row.appendChild(dot);
    row.appendChild(body);
    el.peerList.appendChild(row);
  }
}

function statusLabel(status, platform) {
  const plat =
    platform === "windows" ? "Windows" : platform === "darwin" ? "macOS" : "";
  switch (status) {
    case "connected":
      return plat ? `已连接 · ${plat}` : "已连接";
    case "pending":
      return "等待确认";
    case "denied":
      return "已拒绝";
    case "key-mismatch":
      return "密钥不匹配";
    default:
      return plat ? `离线 · ${plat}` : "离线";
  }
}

function renderMessages() {
  el.messages.innerHTML = "";
  if (!state.activePeerId) {
    el.emptyState.style.display = "";
    el.emptyState.textContent = "选择左侧节点开始";
    el.messages.appendChild(el.emptyState);
    return;
  }
  if (!state.messages.length) {
    el.emptyState.style.display = "";
    el.emptyState.textContent = "还没有消息";
    el.messages.appendChild(el.emptyState);
    return;
  }
  el.emptyState.style.display = "none";

  for (const msg of state.messages) {
    el.messages.appendChild(renderMessage(msg));
  }
  el.messages.scrollTop = el.messages.scrollHeight;
}

function renderMessage(msg) {
  const wrap = document.createElement("div");
  wrap.className = "msg" + (msg.direction === "out" ? " out" : "");

  if (msg.kind === "file") {
    const file = (msg.files && msg.files[0]) || {};
    wrap.classList.add("file");
    const icon = document.createElement("span");
    icon.className = "msg-file-icon";
    icon.textContent = "📎";
    const body = document.createElement("div");
    const name = document.createElement("div");
    name.className = "msg-file-name";
    name.textContent = file.name || msg.body;
    const size = document.createElement("div");
    size.className = "msg-file-size";
    size.textContent = formatSize(file.size);
    body.appendChild(name);
    body.appendChild(size);
    wrap.appendChild(icon);
    wrap.appendChild(body);
    wrap.onclick = () => revealFile(file.path);
    return wrap;
  }

  // Text message: images are embedded via [[img:<id>]] tokens.
  for (const part of splitImageTokens(msg.body)) {
    if (part.token) {
      const file = findFile(msg.files, part.token);
      if (file && file.imageUrl) {
        const img = document.createElement("img");
        img.src = file.imageUrl;
        img.onclick = () => {
          window.open(file.imageUrl, "_blank");
        };
        wrap.appendChild(img);
      } else {
        // The token does not match an attachment in this message. It may
        // be text the user typed, so show it as it was written.
        const literal = document.createElement("span");
        literal.textContent = `[[img:${part.token}]]`;
        wrap.appendChild(literal);
      }
    } else if (part.text) {
      const span = document.createElement("span");
      span.textContent = part.text;
      wrap.appendChild(span);
    }
  }

  const toolbar = document.createElement("div");
  toolbar.className = "msg-toolbar";

  const copyBtn = document.createElement("button");
  copyBtn.className = "msg-tool";
  copyBtn.textContent = "复制";
  copyBtn.onclick = () => copyMessage(msg);
  toolbar.appendChild(copyBtn);

  const time = document.createElement("span");
  time.className = "msg-file-size";
  time.style.alignSelf = "center";
  time.style.marginLeft = "4px";
  time.textContent = formatTime(msg.sentAt || msg.createdAt);
  toolbar.appendChild(time);

  wrap.appendChild(toolbar);
  return wrap;
}

const TOKEN_RE = /\[\[img:([^\]]+)\]\]/g;

function splitImageTokens(text) {
  const parts = [];
  let last = 0;
  let match;
  TOKEN_RE.lastIndex = 0;
  while ((match = TOKEN_RE.exec(text)) !== null) {
    if (match.index > last) {
      parts.push({ text: text.slice(last, match.index) });
    }
    parts.push({ token: match[1] });
    last = match.index + match[0].length;
  }
  if (last < text.length) {
    parts.push({ text: text.slice(last) });
  }
  return parts;
}

function findFile(files, id) {
  if (!files) return null;
  return files.find((f) => f.id === id) || null;
}

function renderStatus() {
  const s = state.status;
  if (!s) return;
  el.nodeName.textContent = s.nodeName || "本机";
  el.nodeMeta.textContent = s.fingerprint ? `fp ${s.fingerprint}` : "未设密钥";
  el.autocopy.checked = !!s.autoCopy;

  if (!s.hasSecret) {
    el.statusDot.className = "status-dot warn";
    el.statusText.textContent = "未设置共享密钥";
  } else {
    el.statusDot.className = "status-dot ok";
    el.statusText.textContent = `密钥 ${s.fingerprint} · 端口 ${s.port}`;
  }

  el.inviteOut.value = s.inviteCode || "";
  el.fingerprintText.textContent = s.hasSecret
    ? `当前指纹 ${s.fingerprint}`
    : "";
  if (!el.nameInput.value) el.nameInput.value = s.nodeName || "";
}

// ---------- actions ----------

async function selectPeer(peerId) {
  state.activePeerId = peerId;
  renderPeers();
  const peer = state.peers.find((p) => p.id === peerId);
  el.chatPeerName.textContent = peer ? peer.name || peer.id : "未选择节点";
  el.chatPeerMeta.textContent = peer
    ? statusLabel(peer.status, peer.platform)
    : "";
  try {
    state.messages = (await api.messages(peerId, 500)) || [];
  } catch (err) {
    state.messages = [];
  }
  renderMessages();
}

async function sendCurrent() {
  const text = el.input.value.trim();
  if (!text) return;
  if (!state.activePeerId) {
    toast("先选择一个节点", "error");
    return;
  }
  try {
    await api.sendText(state.activePeerId, text);
    el.input.value = "";
  } catch (err) {
    toast(errorText(err), "error");
  }
}

async function copyMessage(msg) {
  try {
    await api.copyText(msg.body);
    toast("已复制");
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

async function sendImageDataUrl(dataUrl) {
  if (!state.activePeerId) {
    toast("先选择一个节点", "error");
    return;
  }
  try {
    await api.sendImageDataUrl(state.activePeerId, dataUrl);
    toast("图片已发送");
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

// sendFile sends a dropped file as its own message.
//
// The webview cannot hand over a file path, so the file is read here and
// handed to the backend as a data URL.
async function sendFile(file) {
  if (!state.activePeerId) {
    toast("先选择一个节点", "error");
    return;
  }
  if (file.size > 200 * 1024 * 1024) {
    toast("文件超过 200 MB 上限", "error");
    return;
  }
  el.attachPreview.textContent = `正在读取：${file.name}`;
  const reader = new FileReader();
  reader.onload = async () => {
    el.attachPreview.textContent = "";
    try {
      await api.sendFileDataUrl(state.activePeerId, file.name, reader.result);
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

// ---------- events ----------

function applyEvent(ev) {
  if (!ev || !ev.type) return;
  switch (ev.type) {
    case "message":
      if (ev.peerId === state.activePeerId && ev.message) {
        state.messages.push(ev.message);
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
  const peer = state.peers.find((p) => p.id === state.activePeerId);
  if (peer) {
    el.chatPeerName.textContent = peer.name || peer.id;
    el.chatPeerMeta.textContent = statusLabel(peer.status, peer.platform);
  }
}

async function refreshStatus() {
  try {
    state.status = await api.status();
  } catch (err) {
    return;
  }
  renderStatus();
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
// image, a file becomes a file message, text stays in the input.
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
    // A pasted file that is not an image is sent as a file message.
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

document.getElementById("approval-allow").onclick = () => resolveApproval(true);
document.getElementById("approval-deny").onclick = () => resolveApproval(false);

function resolveApproval(allow) {
  if (!state.pendingApproval) return;
  const peerId = state.pendingApproval.id;
  state.pendingApproval = null;
  el.approvalDialog.close();
  api.approvePeer(peerId, allow);
}

// The backend asks the frontend when an unknown peer wants to connect.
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
  await refreshStatus();
  await refreshPeers();
  renderMessages();
  setInterval(refreshPeers, 3000);
})();
