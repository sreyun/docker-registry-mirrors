"use strict";
// swr-mirror 同步服务页面：无依赖；所有来自服务端的文本都先转义再渲染（CSP 禁止内联脚本与样式）。

const $ = (id) => document.getElementById(id);
const KIND = { image: "镜像", hf: "HF 模型", file: "文件", model: "Ollama" };
const STATUS = { queued: "排队中", running: "同步中", succeeded: "成功", failed: "失败", canceled: "已取消", pending: "待审批", rejected: "已拒绝" };
const ROLE = { admin: "管理员", submitter: "提交者", viewer: "访客" };
const isActive = (s) => s === "queued" || s === "running";
const isOpen = (s) => isActive(s) || s === "pending";
let config = { targets: [] };
let timers = [];

// ---------- 通用 ----------
function esc(s) {
  return String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
}
function token() { return localStorage.getItem("swr-mirror-token") || ""; }
function setToken(t) { if (t) localStorage.setItem("swr-mirror-token", t); else localStorage.removeItem("swr-mirror-token"); }
function authHeaders(tok = token()) { return tok ? { Authorization: "Bearer " + tok } : {}; }
async function api(path, opts = {}) {
  const headers = Object.assign(authHeaders(), opts.headers || {});
  if (opts.body && typeof opts.body === "string") headers["Content-Type"] = "application/json";
  const resp = await fetch(path, Object.assign({}, opts, { headers }));
  let data = null;
  try { data = await resp.json(); } catch (e) { /* 非 JSON */ }
  if (!resp.ok) {
    const err = new Error((data && data.error) || "HTTP " + resp.status);
    err.status = resp.status;
    throw err;
  }
  return data;
}
const post = (path, body) => api(path, { method: "POST", body: body === undefined ? undefined : JSON.stringify(body) });
const pad = (n) => String(n).padStart(2, "0");
function fmtTime(s) {
  if (!s) return "";
  const d = new Date(s);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}
function ago(s) {
  if (!s) return "";
  const sec = (Date.now() - new Date(s).getTime()) / 1000;
  if (sec < 60) return "刚刚";
  if (sec < 3600) return Math.floor(sec / 60) + " 分钟前";
  if (sec < 86400) return Math.floor(sec / 3600) + " 小时前";
  if (sec < 86400 * 30) return Math.floor(sec / 86400) + " 天前";
  return fmtTime(s).slice(0, 10);
}
function dur(a, b) {
  if (!a) return "";
  const s = Math.max(0, Math.round(((b ? new Date(b) : new Date()) - new Date(a)) / 1000));
  if (s < 60) return s + " 秒";
  if (s < 3600) return Math.floor(s / 60) + " 分 " + (s % 60) + " 秒";
  return Math.floor(s / 3600) + " 小时 " + Math.floor((s % 3600) / 60) + " 分";
}
function human(n) {
  if (!n) return "0 B";
  const u = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
  return (i >= 3 ? n.toFixed(1) : Math.round(n)) + " " + u[i];
}
function badge(status) { return `<span class="badge s-${esc(status)}">${esc(STATUS[status] || status)}</span>`; }
function kindTag(k) { return `<span class="kind k-${esc(k)}">${esc(KIND[k] || k)}</span>`; }
function items(input) { return String(input || "").split("\n").filter(Boolean); }
function summary(input, n = 1) {
  const xs = items(input);
  return xs.slice(0, n).join("、") + (xs.length > n ? ` 等 ${xs.length} 项` : "");
}
function icon(name) {
  const p = {
    empty: "M21 8l-9-5-9 5 9 5 9-5zM3 8v8l9 5 9-5V8",
    jobs: "M8 6h13M8 12h13M8 18h13M3 6h.01M3 12h.01M3 18h.01",
    bell: "M18 8a6 6 0 0 0-12 0c0 7-3 9-3 9h18s-3-2-3-9",
    shield: "M12 3l8 3v6c0 5-3.5 8-8 9-4.5-1-8-4-8-9V6z",
    up: "M6 15l6-6 6 6", down: "M6 9l6 6 6-6", refresh: "M21 12a9 9 0 1 1-3-6.7M21 4v5h-5",
  }[name];
  return `<svg viewBox="0 0 24 24"><path d="${p}"/></svg>`;
}
function emptyState(ic, title, text, action) {
  return `<div class="empty">${icon(ic)}<div><strong>${esc(title)}</strong></div>${text ? `<p>${esc(text)}</p>` : ""}${action || ""}</div>`;
}
function every(ms, fn) { timers.push(setInterval(fn, ms)); }

// 提示
function toast(msg, kind = "ok", ms = 3500) {
  const t = document.createElement("div");
  t.className = "toast " + kind;
  t.textContent = msg;
  $("toasts").appendChild(t);
  setTimeout(() => t.remove(), ms);
}
const fail = (e) => toast(e.message || String(e), "bad", 6000);

// 复制
function copyText(text, btn) {
  navigator.clipboard.writeText(text).then(() => {
    if (btn) { const o = btn.textContent; btn.textContent = "已复制"; setTimeout(() => (btn.textContent = o), 1500); }
    else toast("已复制");
  }).catch(() => toast("复制失败，请手动选择复制", "bad"));
}
function copyBtn(text) {
  const b = document.createElement("button");
  b.type = "button";
  b.className = "copy-btn";
  b.textContent = "复制";
  b.addEventListener("click", (e) => { e.stopPropagation(); copyText(text, b); });
  return b;
}
function setCode(pre, text) {
  pre.textContent = text;
  pre.appendChild(copyBtn(text));
}
// 带令牌下载（READ_AUTH 时普通链接拿不到文件）
async function download(path, name) {
  const resp = await fetch(path, { headers: authHeaders() });
  if (!resp.ok) { toast("下载失败：HTTP " + resp.status, "bad"); return; }
  const url = URL.createObjectURL(await resp.blob());
  const a = document.createElement("a");
  a.href = url; a.download = name;
  document.body.appendChild(a); a.click(); a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 10000);
}

// ---------- 弹窗 ----------
let modalNode = null;
let modalCancel = null;
function closeModal() {
  if (modalNode) { $("stash").appendChild(modalNode); modalNode = null; }
  $("modal").hidden = true;
  const c = modalCancel;
  modalCancel = null;
  if (c) c();
}
// buttons: [{ text, kind: "primary" | "danger" | "ghost", left, onClick }]；onClick 返回 false 时不关闭
function openModal({ title, body, buttons = [], size, onCancel }) {
  closeModal();
  modalCancel = onCancel || null;
  $("modal-title").textContent = title;
  const b = $("modal-body");
  b.innerHTML = "";
  if (typeof body === "string") b.innerHTML = body;
  else { modalNode = body; body.hidden = false; b.appendChild(body); }
  const foot = $("modal-foot");
  foot.innerHTML = "";
  for (const spec of buttons) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "btn " + (spec.kind || "ghost") + (spec.left ? " left" : "");
    btn.textContent = spec.text;
    btn.addEventListener("click", async () => {
      if (!spec.onClick) return closeModal();
      const text = btn.textContent;
      btn.disabled = true;
      btn.innerHTML = `<span class="spin"></span>${esc(text)}`;
      let keep = false;
      try { keep = (await spec.onClick(btn)) === false; } catch (e) { fail(e); keep = true; }
      btn.disabled = false;
      btn.textContent = text;
      if (!keep) { modalCancel = null; closeModal(); }
    });
    foot.appendChild(btn);
  }
  $("modal").querySelector(".modal-box").classList.toggle("sm", size === "sm");
  $("modal").hidden = false;
  const first = b.querySelector("input:not([type=hidden]):not([type=radio]):not([type=checkbox]), textarea");
  if (first) setTimeout(() => first.focus(), 30);
}
function confirmDialog(text, { ok = "确定", danger = false, title = "请确认" } = {}) {
  return new Promise((resolve) => {
    openModal({
      title, size: "sm", body: `<p>${esc(text)}</p>`, onCancel: () => resolve(false),
      buttons: [{ text: "取消" }, { text: ok, kind: danger ? "danger" : "primary", onClick: () => resolve(true) }],
    });
  });
}
$("modal-x").addEventListener("click", closeModal);
$("modal").addEventListener("mousedown", (e) => { if (e.target === $("modal")) closeModal(); });
document.addEventListener("keydown", (e) => { if (e.key === "Escape" && !$("modal").hidden) closeModal(); });

// ---------- Markdown（同步结果）：只支持同步脚本用到的语法 ----------
function inline(s) {
  const codes = [];
  s = s.replace(/`([^`]+)`/g, (_, c) => { codes.push(c); return `\u0000${codes.length - 1}\u0000`; });
  s = s.replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, (m, text, url) => {
    const u = url.replace(/&amp;/g, "&");
    if (!/^(https?:\/\/|#|\/)/.test(u)) return m;
    return `<a href="${esc(u)}" target="_blank" rel="noopener noreferrer">${text}</a>`;
  });
  s = s.replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>");
  return s.replace(/\u0000(\d+)\u0000/g, (_, i) => `<code>${codes[+i]}</code>`);
}
function markdown(src) {
  const lines = String(src || "").replace(/\r/g, "").split("\n");
  let html = "", inCode = false, code = [], list = 0, para = [];
  const flushPara = () => { if (para.length) { html += `<p>${para.map((l) => inline(esc(l))).join("<br>")}</p>`; para = []; } };
  const closeList = () => { while (list > 0) { html += "</ul>"; list--; } };
  for (const line of lines) {
    if (inCode) {
      if (/^```/.test(line)) { html += `<pre class="code">${esc(code.join("\n"))}</pre>`; inCode = false; code = []; }
      else code.push(line);
      continue;
    }
    if (/^```/.test(line)) { flushPara(); closeList(); inCode = true; continue; }
    let m;
    if ((m = line.match(/^(#{1,4})\s+(.*)$/))) { flushPara(); closeList(); html += `<h3>${inline(esc(m[2]))}</h3>`; continue; }
    if ((m = line.match(/^(\s*)- (.*)$/))) {
      flushPara();
      const depth = Math.floor(m[1].length / 2) + 1;
      while (list < depth) { html += "<ul>"; list++; }
      while (list > depth) { html += "</ul>"; list--; }
      html += `<li>${inline(esc(m[2]))}</li>`;
      continue;
    }
    if ((m = line.match(/^>\s?(.*)$/))) { flushPara(); closeList(); html += `<blockquote>${inline(esc(m[1]))}</blockquote>`; continue; }
    if ((m = line.match(/^<details><summary>(.*)<\/summary>$/))) { flushPara(); closeList(); html += `<details><summary>${inline(esc(m[1]))}</summary>`; continue; }
    if (line.trim() === "</details>") { flushPara(); closeList(); html += "</details>"; continue; }
    if (line.trim() === "") { flushPara(); closeList(); continue; }
    closeList();
    para.push(line);
  }
  if (inCode) html += `<pre class="code">${esc(code.join("\n"))}</pre>`;
  flushPara(); closeList();
  return html;
}
// 结果里的代码块加上复制按钮
function enhanceCode(root) {
  root.querySelectorAll("pre.code").forEach((pre) => { if (!pre.querySelector(".copy-btn")) pre.appendChild(copyBtn(pre.textContent)); });
}

// ---------- 身份 ----------
async function loadConfig(tok) {
  const resp = await fetch("/api/config", { headers: authHeaders(tok) });
  return resp.json();
}
async function refreshConfig() {
  try { config = await loadConfig(); } catch (e) { return; }
  if (config.token_invalid) {
    setToken("");
    toast("保存的令牌已失效，请重新登录", "bad");
    config = await loadConfig();
  }
  applyRole();
}
function applyRole() {
  const role = config.role || "viewer";
  $("role-badge").textContent = ROLE[role];
  $("role-badge").className = "role " + role;
  $("login-btn").textContent = token() ? "退出" : "登录";
  document.querySelectorAll(".admin-only").forEach((el) => (el.hidden = role !== "admin"));
  $("version").textContent = config.version ? "版本 " + config.version : "";
  const p = primaryTarget();
  $("sidebar-foot").innerHTML = p ? `主仓库<br><code>${esc(p.mirror)}</code>` : (role === "admin" ? `<a href="#/targets">还没有目标仓库</a>` : "还没有目标仓库");
}
const isAdmin = () => config.role === "admin";
const canSubmit = () => config.role === "admin" || config.role === "submitter";
function primaryTarget() { const ts = config.targets || []; return ts.find((t) => t.primary) || ts[0]; }
function openLogin() {
  const f = $("login-form");
  f.reset();
  $("login-msg").innerHTML = "";
  openModal({
    title: "登录", body: f, size: "sm",
    buttons: [{ text: "取消" }, {
      text: "登录", kind: "primary", onClick: async () => {
        const tok = $("login-token").value.trim();
        if (!tok) { $("login-msg").innerHTML = `<div class="bad">请填写令牌</div>`; return false; }
        const c = await loadConfig(tok);
        if (c.role === "viewer") { $("login-msg").innerHTML = `<div class="bad">令牌不正确</div>`; return false; }
        setToken(tok);
        config = c;
        applyRole();
        toast(`已登录：${ROLE[c.role]}`);
        setTimeout(route, 0);
      },
    }],
  });
}
$("login-form").addEventListener("submit", (e) => { e.preventDefault(); $("modal-foot").querySelector(".primary").click(); });
$("login-btn").addEventListener("click", async () => {
  if (!token()) return openLogin();
  if (!(await confirmDialog("退出后需要重新填写令牌才能提交同步或管理。", { ok: "退出" }))) return;
  setToken("");
  await refreshConfig();
  toast("已退出");
  route();
});
$("locked-login").addEventListener("click", openLogin);
function needLogin(what) {
  toast(`${what}需要登录`, "bad");
  openLogin();
}

// ---------- 框架 ----------
function show(view, crumbs) {
  document.querySelectorAll(".view").forEach((v) => (v.hidden = v.id !== "view-" + view));
  const nav = { job: "jobs" }[view] || view;
  document.querySelectorAll("[data-nav]").forEach((a) => a.classList.toggle("active", a.dataset.nav === nav));
  $("crumbs").innerHTML = crumbs.map((c, i) => (i < crumbs.length - 1 && c.h ? `<a href="${c.h}">${esc(c.t)}</a><span class="sep">/</span>` : `<span>${esc(c.t)}</span>` + (i < crumbs.length - 1 ? `<span class="sep">/</span>` : ""))).join("");
  document.title = crumbs[crumbs.length - 1].t + " · swr-mirror";
  $("sidebar").classList.remove("open");
  $("scrim").hidden = true;
}
$("menu-btn").addEventListener("click", () => { $("sidebar").classList.add("open"); $("scrim").hidden = false; });
$("scrim").addEventListener("click", () => { $("sidebar").classList.remove("open"); $("scrim").hidden = true; });

// 侧栏角标：进行中 + 待审批的任务，出错的订阅
async function refreshBadges() {
  try {
    const data = await api("/api/jobs?limit=200");
    const n = data.jobs.filter((j) => isOpen(j.status)).length;
    $("badge-jobs").hidden = !n;
    $("badge-jobs").textContent = n;
  } catch (e) { $("badge-jobs").hidden = true; }
  try {
    const data = await api("/api/subscriptions");
    const n = (data.subscriptions || []).filter((s) => s.last_error && !s.disabled).length;
    $("badge-subs").hidden = !n;
    $("badge-subs").textContent = n;
  } catch (e) { $("badge-subs").hidden = true; }
}

function parseHash() {
  const h = location.hash.replace(/^#/, "") || "/";
  const [path, qs] = h.split("?");
  return { path, q: new URLSearchParams(qs || "") };
}
let lastPath = "";
async function route() {
  timers.forEach(clearInterval);
  timers = [];
  if (!$("modal").hidden) { modalCancel = null; closeModal(); }
  const { path, q } = parseHash();
  if (path !== lastPath) window.scrollTo(0, 0);
  lastPath = path;
  if (config.read_auth && config.role === "viewer" && path !== "/client") {
    show("locked", [{ t: "需要登录" }]);
    return;
  }
  let m;
  try {
    if ((m = path.match(/^\/jobs\/(\d+)$/))) return await jobView(+m[1]);
    switch (path) {
      case "/new": return newView(q);
      case "/jobs": return await jobsView(q);
      case "/catalog": return await catalogView();
      case "/subs": return await subsView();
      case "/targets": return await targetsView();
      case "/policy": return await policyView();
      case "/security": return await securityView();
      case "/notify": return await notifyView();
      case "/client": return clientView();
      default: return await overview();
    }
  } catch (e) {
    if (e.status === 401 || e.status === 403) needLogin("这个页面");
    else fail(e);
  }
}

// 提交同步（工作台快速同步与新建同步共用）
async function submitInput(input, multi) {
  if (!canSubmit()) { needLogin("提交同步"); return null; }
  const r = await post("/api/jobs", { input, multi_arch: multi });
  const pending = r.jobs.filter((j) => j.status === "pending").length;
  let msg = `已提交 ${r.jobs.length} 个任务`;
  if (pending) msg += `，其中 ${pending} 个等待管理员审批`;
  if (r.skipped && r.skipped.length) msg += `\n已跳过：${r.skipped.join("；")}`;
  toast(msg, "ok", r.skipped && r.skipped.length ? 8000 : 3500);
  location.hash = r.jobs.length === 1 ? "#/jobs/" + r.jobs[0].id : "#/jobs";
  return r;
}

// ---------- 工作台 ----------
async function overview() {
  show("overview", [{ t: "工作台" }]);
  const render = async () => {
    const [jobsR, subsR, storeR] = await Promise.allSettled([api("/api/jobs?limit=500"), api("/api/subscriptions"), api("/api/storage")]);
    const jobs = jobsR.status === "fulfilled" ? jobsR.value.jobs : [];
    const subs = subsR.status === "fulfilled" ? subsR.value.subscriptions || [] : [];
    const store = storeR.status === "fulfilled" ? storeR.value : null;
    const hasTarget = (config.targets || []).length > 0;

    // 新手引导
    if (!hasTarget || !jobs.length) {
      const step = (done, n, title, text, link) => `<div class="step ${done ? "done" : ""}"><span class="num">${done ? "✓" : n}</span><div><strong>${title}</strong><p>${text}</p>${done ? "" : link}</div></div>`;
      $("onboarding").innerHTML = `<div class="onboard"><h2>开始使用</h2><p class="muted small">三步把海外的镜像、模型和文件同步到内网仓库。</p><div class="steps">` +
        step(hasTarget, 1, "配置目标仓库", "自带仓库、华为云、阿里云、腾讯云或 Harbor", isAdmin() ? `<a class="btn primary sm" href="#/targets">添加目标仓库</a>` : `<span class="muted small">需要管理员登录</span>`) +
        step(jobs.length > 0, 2, "提交第一个同步", "镜像、Ollama / HuggingFace 模型、Release 文件", `<a class="btn sm" href="#/new">新建同步</a>`) +
        step(false, 3, "配置客户端", "命令行一条命令拉取并改回原名", `<a class="btn sm" href="#/client">查看说明</a>`) +
        `</div></div>`;
    } else $("onboarding").innerHTML = "";

    // 统计
    const week = Date.now() - 7 * 86400e3;
    const recent = jobs.filter((j) => new Date(j.created_at).getTime() > week);
    const ok = recent.filter((j) => j.status === "succeeded").length;
    const bad = recent.filter((j) => j.status === "failed").length;
    const active = jobs.filter((j) => isActive(j.status)).length;
    const pending = jobs.filter((j) => j.status === "pending");
    const subErr = subs.filter((s) => s.last_error && !s.disabled).length;
    const rate = ok + bad ? Math.round((ok / (ok + bad)) * 100) : null;
    let storeTile = `<div class="stat"><div class="k">存储</div><div class="v">—</div><div class="sub">没有统计数据</div></div>`;
    if (store && store.registry_dir) {
      const pct = store.registry_total ? Math.round(((store.registry_total - store.registry_free) / store.registry_total) * 100) : 0;
      storeTile = `<a class="stat ${pct > 90 ? "bad" : ""}" href="#/catalog"><div class="k">自带仓库占用</div><div class="v">${esc(human(store.registry_bytes))}</div>` +
        `<div class="meter"><i class="w0 ${pct > 90 ? "bad" : pct > 75 ? "warn" : ""}" data-w="${pct}"></i></div><div class="sub">磁盘已用 ${pct}% · 剩余 ${esc(human(store.registry_free))}</div></a>`;
    } else if (store && store.synced_bytes) {
      storeTile = `<a class="stat" href="#/catalog"><div class="k">已同步内容</div><div class="v">${esc(human(store.synced_bytes))}</div><div class="sub">按任务记录统计，未去重</div></a>`;
    }
    $("stats").innerHTML =
      `<a class="stat accent" href="#/jobs?f=active"><div class="k">进行中</div><div class="v">${active}</div><div class="sub">排队 ${jobs.filter((j) => j.status === "queued").length} · 同步中 ${jobs.filter((j) => j.status === "running").length}</div></a>` +
      `<a class="stat ${pending.length ? "warn" : ""}" href="#/jobs?f=pending"><div class="k">待审批</div><div class="v">${pending.length}</div><div class="sub">${pending.length ? "需要管理员处理" : "没有待审批的同步"}</div></a>` +
      `<a class="stat ${rate !== null && rate < 80 ? "bad" : "ok"}" href="#/jobs"><div class="k">近 7 天成功率</div><div class="v">${rate === null ? "—" : rate + "<small>%</small>"}</div><div class="sub">成功 ${ok} · 失败 ${bad}</div></a>` +
      `<a class="stat ${subErr ? "warn" : ""}" href="#/subs"><div class="k">订阅</div><div class="v">${subs.filter((s) => !s.disabled).length}</div><div class="sub">${subErr ? subErr + " 个检查出错" : "全部正常"}</div></a>` + storeTile;
    $("stats").querySelectorAll("[data-w]").forEach((el) => (el.style.width = el.dataset.w + "%"));

    // 需要关注
    const att = [];
    if (!hasTarget) att.push(`<div class="attn"><span class="dot bad"></span><div class="body">还没有配置目标仓库，同步会失败。${isAdmin() ? ` <a href="#/targets">去添加</a>` : ""}</div></div>`);
    for (const j of pending.slice(0, 5)) {
      att.push(`<div class="attn"><span class="dot warn"></span><div class="body"><a href="#/jobs/${j.id}">#${j.id} 等待审批</a> <span class="muted small">${esc(ago(j.created_at))} · ${esc(j.requester || "")}</span>` +
        `<span class="mono">${esc(summary(j.input, 2))}</span>${isAdmin() ? `<div class="acts"><button class="btn primary sm" data-approve="${j.id}">批准</button><button class="btn danger-ghost sm" data-reject="${j.id}">拒绝</button></div>` : ""}</div></div>`);
    }
    const day = Date.now() - 86400e3;
    for (const j of jobs.filter((j) => j.status === "failed" && new Date(j.finished_at || j.created_at).getTime() > day).slice(0, 5)) {
      att.push(`<div class="attn"><span class="dot bad"></span><div class="body"><a href="#/jobs/${j.id}">#${j.id} 同步失败</a> <span class="muted small">${esc(ago(j.finished_at))}</span><span class="mono">${esc(summary(j.input, 2))}</span></div></div>`);
    }
    for (const s of subs.filter((s) => s.last_error && !s.disabled).slice(0, 5)) {
      att.push(`<div class="attn"><span class="dot warn"></span><div class="body"><a href="#/subs">订阅「${esc(s.name)}」检查出错</a><span class="mono">${esc(s.last_error)}</span></div></div>`);
    }
    if (store && store.registry_total && store.registry_free / store.registry_total < 0.1) {
      att.push(`<div class="attn"><span class="dot bad"></span><div class="body">自带仓库所在磁盘剩余不足 10%（${esc(human(store.registry_free))}）。可以在「已同步内容」中删除不需要的标签，再执行仓库垃圾回收。</div></div>`);
    }
    $("attention").innerHTML = att.length ? att.join("") : `<div class="attn"><span class="dot ok"></span><div class="body">一切正常，没有需要处理的事项。</div></div>`;
    $("attention").querySelectorAll("[data-approve]").forEach((b) => b.addEventListener("click", () => decide(b.dataset.approve, "approve").then(render)));
    $("attention").querySelectorAll("[data-reject]").forEach((b) => b.addEventListener("click", () => decide(b.dataset.reject, "reject").then(render)));

    // 最近任务
    $("recent-jobs").innerHTML = jobs.length ? `<div class="joblist">` + jobs.slice(0, 6).map((j) =>
      `<a class="row" href="#/jobs/${j.id}"><span class="id">#${j.id}</span>${kindTag(j.kind)}<span class="what">${esc(summary(j.input))}</span>${badge(j.status)}<span class="when hide-sm">${esc(ago(j.created_at))}</span></a>`).join("") + `</div>`
      : emptyState("jobs", "还没有任务", "在上方输入框里填一个镜像名试试。");
  };
  const p = primaryTarget();
  $("quick-target").innerHTML = p ? `同步到 <code>${esc(p.mirror)}</code>${(config.targets || []).length > 1 ? `，并复制到另外 ${config.targets.length - 1} 个仓库` : ""}` : "";
  await render();
  every(10000, () => render().catch(() => {}));
}
async function decide(id, act) {
  if (act === "reject" && !(await confirmDialog(`拒绝任务 #${id}？提交者需要重新提交。`, { ok: "拒绝", danger: true }))) return;
  try {
    await post(`/api/jobs/${id}/${act}`);
    toast(act === "approve" ? `已批准 #${id}，开始同步` : `已拒绝 #${id}`);
    refreshBadges();
  } catch (e) { fail(e); }
}
$("quick-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const v = $("quick-input").value.trim();
  if (!v) return $("quick-input").focus();
  try { if (await submitInput(v, true)) $("quick-input").value = ""; } catch (err) { fail(err); }
});

// ---------- 新建同步 ----------
function countInput() {
  const n = $("input").value.split("\n").map((l) => l.replace(/#.*$/, "")).join(" ").split(/[\s,;]+/).filter(Boolean).length;
  $("input-count").textContent = n ? `共 ${n} 项` : "";
}
function newView(q) {
  show("new", [{ t: "新建同步" }]);
  const p = primaryTarget();
  $("new-target").innerHTML = p ? `同步到主仓库 <code>${esc(p.mirror)}</code>` : `<span class="bad">还没有配置目标仓库</span>`;
  if (q.get("input")) $("input").value = q.get("input");
  countInput();
  $("input").focus();
}
function setNewTab(tab) {
  document.querySelectorAll("#view-new [data-tab]").forEach((b) => b.classList.toggle("active", b.dataset.tab === tab));
  $("drop").hidden = tab !== "file";
}
document.querySelectorAll("#view-new [data-tab]").forEach((b) => b.addEventListener("click", () => setNewTab(b.dataset.tab)));
async function extractImages(name, body) {
  const resp = await fetch("/api/extract?name=" + encodeURIComponent(name), { method: "POST", headers: authHeaders(), body });
  const data = await resp.json().catch(() => ({}));
  if (!resp.ok) throw new Error(data.error || "HTTP " + resp.status);
  return data;
}
function showImport(r, from, replace) {
  const imgs = r.images || [];
  $("import-result").innerHTML = `<div class="import-box"><div class="${imgs.length ? "ok" : "bad"}">${imgs.length ? "✓" : "✗"} 从 ${esc(from)} 找到 ${imgs.length} 个镜像${imgs.length ? "，已填入下方，确认后提交" : ""}</div>` +
    (r.warnings || []).map((w) => `<div class="warn">! ${esc(w)}</div>`).join("") + `</div>`;
  if (imgs.length) {
    const cur = $("input").value.trim();
    $("input").value = replace || !cur ? imgs.join("\n") : cur + "\n" + imgs.join("\n");
    countInput();
  }
}
async function importFile(f) {
  if (!f) return;
  if (f.size > 16 << 20) return toast("文件不能超过 16 MB", "bad");
  try { showImport(await extractImages(f.name, f), f.name, false); setNewTab("manual"); } catch (e) { fail(e); }
}
$("pick-file").addEventListener("click", () => $("file-input").click());
$("file-input").addEventListener("change", (e) => { importFile(e.target.files[0]); e.target.value = ""; });
for (const el of [$("drop"), $("input")]) {
  el.addEventListener("dragover", (e) => { e.preventDefault(); $("drop").classList.add("over"); });
  el.addEventListener("dragleave", () => $("drop").classList.remove("over"));
  el.addEventListener("drop", (e) => {
    e.preventDefault();
    $("drop").classList.remove("over");
    if (e.dataTransfer.files.length) importFile(e.dataTransfer.files[0]);
  });
}
$("extract-btn").addEventListener("click", async () => {
  const text = $("input").value;
  if (!text.trim()) return toast("先把 YAML / Dockerfile 粘贴到输入框", "bad");
  try { showImport(await extractImages("pasted.yaml", text), "输入框", true); } catch (e) { fail(e); }
});
$("input").addEventListener("input", countInput);
document.querySelectorAll("#view-new .example").forEach((b) => b.addEventListener("click", () => {
  const cur = $("input").value.trim();
  $("input").value = (cur ? cur + "\n" : "") + b.dataset.ex;
  countInput();
  $("input").focus();
}));
$("submit-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const input = $("input").value.trim();
  if (!input) return $("input").focus();
  const btn = $("submit-btn");
  btn.disabled = true;
  try {
    if (await submitInput(input, $("multi").checked)) { $("input").value = ""; $("import-result").innerHTML = ""; countInput(); }
  } catch (err) { fail(err); } finally { btn.disabled = false; }
});

// ---------- 任务列表 ----------
let jobFilter = "all", jobPage = 1;
const FILTERS = {
  all: () => true, active: (j) => isActive(j.status), pending: (j) => j.status === "pending",
  succeeded: (j) => j.status === "succeeded", failed: (j) => j.status === "failed", closed: (j) => j.status === "canceled" || j.status === "rejected",
};
const FILTER_LABEL = { all: "全部", active: "进行中", pending: "待审批", succeeded: "成功", failed: "失败", closed: "已取消 / 拒绝" };
async function jobsView(q) {
  show("jobs", [{ t: "任务" }]);
  jobFilter = q.get("f") && FILTERS[q.get("f")] ? q.get("f") : "all";
  jobPage = 1;
  let all = [];
  const render = () => {
    const kw = $("job-search").value.trim().toLowerCase();
    const kind = $("job-kind").value;
    document.querySelectorAll("#job-filter .chip").forEach((c) => {
      c.classList.toggle("active", c.dataset.f === jobFilter);
      const n = all.filter(FILTERS[c.dataset.f]).length;
      c.innerHTML = esc(FILTER_LABEL[c.dataset.f]) + (c.dataset.f !== "all" && n ? `<span class="n">${n}</span>` : "");
    });
    const hits = all.filter(FILTERS[jobFilter]).filter((j) => !kind || j.kind === kind)
      .filter((j) => !kw || j.input.toLowerCase().includes(kw) || (j.requester || "").toLowerCase().includes(kw) || String(j.id) === kw);
    const per = 30, shown = hits.slice(0, jobPage * per);
    if (!hits.length) {
      $("jobs-table").innerHTML = emptyState("jobs", all.length ? "没有符合条件的任务" : "还没有任务", all.length ? "换个筛选条件试试。" : "", all.length ? "" : `<a class="btn primary" href="#/new">新建同步</a>`);
      return;
    }
    $("jobs-table").innerHTML = `<div class="table-wrap"><table><thead><tr><th>#</th><th>内容</th><th>类型</th><th>状态</th><th class="hide-sm">提交者</th><th>提交时间</th><th class="hide-sm">耗时</th></tr></thead><tbody>` +
      shown.map((j) => `<tr class="row-link" data-id="${j.id}"><td class="muted">${j.id}</td><td><div class="mono clamp">${esc(summary(j.input, 2))}</div></td><td>${kindTag(j.kind)}</td><td>${badge(j.status)}</td>` +
        `<td class="hide-sm small">${esc(j.requester || "")}</td><td class="nowrap small" title="${esc(fmtTime(j.created_at))}">${esc(ago(j.created_at))}</td><td class="hide-sm nowrap small muted">${esc(j.started_at ? dur(j.started_at, j.finished_at) : "")}</td></tr>`).join("") +
      `</tbody></table></div>` + (hits.length > shown.length ? `<div class="pager">显示 ${shown.length} / ${hits.length} <button class="btn sm" id="more-jobs">加载更多</button></div>` : `<div class="pager">共 ${hits.length} 个</div>`);
    $("jobs-table").querySelectorAll("tr[data-id]").forEach((tr) => tr.addEventListener("click", () => (location.hash = "#/jobs/" + tr.dataset.id)));
    if ($("more-jobs")) $("more-jobs").addEventListener("click", () => { jobPage++; render(); });
  };
  const load = async () => { all = (await api("/api/jobs?limit=500")).jobs; render(); };
  $("job-search").oninput = () => { jobPage = 1; render(); };
  $("job-kind").onchange = () => { jobPage = 1; render(); };
  document.querySelectorAll("#job-filter .chip").forEach((c) => (c.onclick = () => { jobFilter = c.dataset.f; jobPage = 1; render(); }));
  await load();
  every(6000, () => { if (all.some((j) => isOpen(j.status))) load().catch(() => {}); });
}

// ---------- 任务详情 ----------
async function jobView(id) {
  show("job", [{ t: "任务", h: "#/jobs" }, { t: "#" + id }]);
  let offset = 0, logDone = false;
  $("job-log").textContent = "";
  $("job-report").innerHTML = "";
  $("job-results").innerHTML = "";
  setJobTab("result");
  const tick = async () => {
    const j = await api("/api/jobs/" + id);
    $("job-title").innerHTML = `${esc(KIND[j.kind] || j.kind)}同步 #${j.id} ${badge(j.status)}`;
    const meta = [["提交者", j.requester], ["提交时间", fmtTime(j.created_at)], ["开始", fmtTime(j.started_at)], [j.finished_at ? "耗时" : "已运行", j.started_at ? dur(j.started_at, j.finished_at) : ""], ["架构", j.kind === "image" ? (j.multi_arch ? "全部" : "仅 linux/amd64") : ""]];
    $("job-meta").innerHTML = meta.filter((m) => m[1]).map((m) => `<span>${m[0]} <b>${esc(m[1])}</b></span>`).join("");
    const xs = items(j.input);
    $("job-items").innerHTML = xs.slice(0, 40).map((x) => `<code>${esc(x)}</code>`).join("") + (xs.length > 40 ? `<span class="muted small">等 ${xs.length} 项</span>` : "");
    const banners = {
      pending: ["warn", "这次同步需要管理员审批（同步策略）。" + (isAdmin() ? "确认内容无误后点「批准」。" : "批准后会自动开始。")],
      rejected: ["bad", j.note || "管理员拒绝了这次同步。"],
      queued: ["info", "排队中，前面的任务完成后开始。"],
    };
    const bn = banners[j.status];
    $("job-banner").innerHTML = bn ? `<div class="banner ${bn[0]}">${esc(bn[1])}</div>` : j.note ? `<div class="banner info">${esc(j.note)}</div>` : "";
    renderResults(j);
    $("job-report").innerHTML = markdown(j.report) || (isOpen(j.status) ? `<p class="muted">${j.status === "running" ? "同步中，结果会显示在这里；切换到「运行日志」可以看到实时进度。" : "还没有开始。"}</p>` : "");
    enhanceCode($("job-report"));
    const pending = j.status === "pending";
    $("job-cancel").hidden = !(isOpen(j.status) && canSubmit());
    $("job-retry").hidden = isOpen(j.status) || !canSubmit();
    $("job-approve").hidden = $("job-reject").hidden = !(pending && isAdmin());
    if (!logDone) {
      try {
        const lg = await api(`/api/jobs/${id}/log?offset=${offset}`);
        if (lg.offset < offset) $("job-log").textContent = "";
        if (lg.text) {
          if (!offset) $("job-log").textContent = "";
          $("job-log").textContent += lg.text;
          if ($("follow").checked) $("job-log").scrollTop = $("job-log").scrollHeight;
        }
        offset = lg.offset;
        logDone = lg.done && !pending;
      } catch (e) { /* 日志读取失败不影响页面 */ }
    }
    if (!$("job-log").textContent) $("job-log").textContent = pending ? "批准后开始运行。" : "（暂无日志）";
    return j;
  };
  const j = await tick();
  if (isOpen(j.status)) {
    every(2500, async () => {
      try {
        const cur = await tick();
        if (!isOpen(cur.status)) { timers.forEach(clearInterval); timers = []; refreshBadges(); }
      } catch (e) { /* 忽略 */ }
    });
  }
  $("job-cancel").onclick = async () => {
    if (!(await confirmDialog("取消这个任务？已推送的内容会保留，重新同步时可以复用。", { ok: "取消任务", danger: true }))) return;
    try { await post(`/api/jobs/${id}/cancel`); toast("已取消"); route(); } catch (e) { fail(e); }
  };
  $("job-retry").onclick = async () => {
    try {
      const r = await post(`/api/jobs/${id}/retry`);
      toast("已重新提交" + (r.jobs[0].status === "pending" ? "，等待管理员审批" : ""));
      location.hash = "#/jobs/" + r.jobs[0].id;
    } catch (e) { fail(e); }
  };
  $("job-approve").onclick = () => decide(id, "approve").then(route);
  $("job-reject").onclick = () => decide(id, "reject").then(route);
}
function setJobTab(tab) {
  document.querySelectorAll("[data-jtab]").forEach((b) => b.classList.toggle("active", b.dataset.jtab === tab));
  $("jtab-result").hidden = tab !== "result";
  $("jtab-log").hidden = tab !== "log";
  if (tab === "log" && $("follow").checked) $("job-log").scrollTop = $("job-log").scrollHeight;
}
document.querySelectorAll("[data-jtab]").forEach((b) => b.addEventListener("click", () => setJobTab(b.dataset.jtab)));
function vulChips(c) {
  const n = (k) => (c && c[k]) || 0;
  return `<span class="vul" title="严重 / 高危 / 中危 / 低危"><span class="c ${n("CRITICAL") ? "n" : ""}">严重 ${n("CRITICAL")}</span><span class="h ${n("HIGH") ? "n" : ""}">高 ${n("HIGH")}</span><span class="m ${n("MEDIUM") ? "n" : ""}">中 ${n("MEDIUM")}</span><span class="l ${n("LOW") ? "n" : ""}">低 ${n("LOW")}</span></span>`;
}
function renderResults(j) {
  const rs = j.results || [];
  if (!rs.length) { $("job-results").innerHTML = ""; return; }
  const scanned = rs.some((r) => r.scan);
  $("job-results").innerHTML = `<table><thead><tr><th>条目</th><th>结果</th><th class="hide-sm">摘要</th><th>大小</th>${scanned ? "<th>漏洞</th>" : ""}<th></th></tr></thead><tbody>` +
    rs.map((r, i) => {
      const s = r.scan;
      const vul = !scanned ? "" : `<td>${!s ? "" : s.error ? `<span class="bad small">${esc(s.error)}</span>` : vulChips(s.counts)}</td>`;
      const dl = s && !s.error ? (s.report ? `<button class="btn sm" data-f="${esc(s.report)}">漏洞报告</button>` : "") + (s.sbom ? `<button class="btn sm" data-f="${esc(s.sbom)}">SBOM</button>` : "") : "";
      return `<tr><td class="mono">${esc(r.item)}</td><td class="nowrap">${r.ok ? '<span class="ok">✓ 成功</span>' : `<span class="bad">✗ 失败</span><div class="cell-sub">${esc(r.error || "")}</div>`}</td>` +
        `<td class="hide-sm mono small">${r.digest ? `<span title="${esc(r.digest)}">${esc(r.digest.slice(7, 19))}</span> <button class="copy-btn" data-copy="${i}">复制</button>` : ""}</td>` +
        `<td class="nowrap small">${r.size ? esc(human(r.size)) : ""}</td>${vul}<td class="ops">${dl}</td></tr>`;
    }).join("") + `</tbody></table>`;
  $("job-results").querySelectorAll("[data-f]").forEach((b) => b.addEventListener("click", () => download(`/api/jobs/${j.id}/files/${b.dataset.f}`, `job-${j.id}-${b.dataset.f}`)));
  $("job-results").querySelectorAll("[data-copy]").forEach((b) => b.addEventListener("click", () => copyText(rs[+b.dataset.copy].digest, b)));
}

// ---------- 已同步内容 ----------
let catalogItems = [], catKind = "", catPage = 1;
const CAT_LABEL = { "": "全部", image: "镜像", model: "Ollama", hf: "HF 模型", file: "文件" };
function pullCommand(it, tag) {
  tag = tag || it.tags[0] || "latest";
  switch (it.kind) {
    case "image": return `swr-mirror image ${it.source}:${tag}`;
    case "model": return `swr-mirror ollama ${it.source.replace(/^registry\.ollama\.ai\//, "").replace(/^library\//, "")}:${tag}`;
    case "hf": return `swr-mirror hf ${it.source.replace(/^huggingface\.co\//, "")}` + (tag === "main" ? "" : "@" + tag);
    case "file": {
      const i = tag.indexOf("__");
      return i > 0 ? `swr-mirror file https://${it.source}/releases/download/${tag.slice(0, i)}/${tag.slice(i + 2)}` : "";
    }
  }
  return "";
}
function renderCatalog() {
  const kw = $("filter").value.trim().toLowerCase();
  document.querySelectorAll("#cat-filter .chip").forEach((c) => {
    c.classList.toggle("active", c.dataset.k === catKind);
    const n = catalogItems.filter((it) => !c.dataset.k || it.kind === c.dataset.k).length;
    c.innerHTML = esc(CAT_LABEL[c.dataset.k]) + `<span class="n">${n}</span>`;
  });
  const hits = catalogItems.filter((it) => (!catKind || it.kind === catKind) && (!kw || it.source.toLowerCase().includes(kw)));
  if (!hits.length) {
    $("catalog-table").innerHTML = emptyState("empty", catalogItems.length ? "没有匹配的内容" : "还没有同步内容", catalogItems.length ? "" : "同步成功的镜像、模型和文件会出现在这里。", catalogItems.length ? "" : `<a class="btn primary" href="#/new">新建同步</a>`);
    return;
  }
  const per = 50, shown = hits.slice(0, catPage * per);
  $("catalog-table").innerHTML = `<div class="table-wrap"><table><thead><tr><th>类型</th><th>来源</th><th>标签</th><th>获取</th>${isAdmin() ? "<th></th>" : ""}</tr></thead><tbody>` +
    shown.map((it, i) => {
      const tags = it.tags.slice(0, 5).map((t) => `<span class="tag">${esc(t)}</span>`).join("") + (it.tags.length > 5 ? `<span class="muted small">+${it.tags.length - 5}</span>` : "");
      const cmd = pullCommand(it);
      return `<tr><td>${kindTag(it.kind)}</td><td class="mono">${esc(it.source)}${it.size ? `<div class="cell-sub">${esc(human(it.size))}</div>` : ""}</td><td>${tags}</td>` +
        `<td>${cmd ? `<div class="cmd"><code title="${esc(cmd)}">${esc(cmd)}</code><button class="copy-btn" data-cmd="${i}">复制</button></div>` : ""}</td>` +
        (isAdmin() ? `<td class="ops"><button class="btn danger-ghost sm" data-del="${i}">删除</button></td>` : "") + `</tr>`;
    }).join("") + `</tbody></table></div>` +
    (hits.length > shown.length ? `<div class="pager">显示 ${shown.length} / ${hits.length} <button class="btn sm" id="more-cat">加载更多</button></div>` : `<div class="pager">共 ${hits.length} 项</div>`);
  $("catalog-table").querySelectorAll("[data-cmd]").forEach((b) => b.addEventListener("click", () => copyText(pullCommand(shown[+b.dataset.cmd]), b)));
  $("catalog-table").querySelectorAll("[data-del]").forEach((b) => b.addEventListener("click", () => deleteItem(shown[+b.dataset.del])));
  if ($("more-cat")) $("more-cat").addEventListener("click", () => { catPage++; renderCatalog(); });
}
function deleteItem(it) {
  const body = document.createElement("div");
  body.innerHTML = `<p>从<strong>全部启用的目标仓库</strong>删除 <code>${esc(it.source)}</code> 的以下标签。删除后无法恢复，客户端将拉取不到。</p>` +
    `<div class="tag-pick">${it.tags.map((t) => `<label><input type="checkbox" value="${esc(t)}"><span>${esc(t)}</span></label>`).join("")}</div>` +
    `<p class="muted small">自带仓库删除后需要执行垃圾回收才会释放磁盘空间（见 README）；华为云 SWR 通过管理接口按标签删除。</p>`;
  openModal({
    title: "删除已同步内容", body,
    buttons: [{ text: "取消" }, {
      text: "删除所选标签", kind: "danger", onClick: async () => {
        const tags = [...body.querySelectorAll("input:checked")].map((x) => x.value);
        if (!tags.length) { toast("请选择要删除的标签", "bad"); return false; }
        const r = await post("/api/catalog/delete", { kind: it.kind, source: it.source, tags });
        const bad = r.results.filter((x) => !x.ok);
        toast(bad.length ? `部分删除失败：\n${bad.map((x) => `${x.target} ${x.tag}：${x.detail}`).join("\n")}` : `已删除 ${tags.length} 个标签`, bad.length ? "bad" : "ok", bad.length ? 10000 : 3500);
        setTimeout(catalogView, 0);
      },
    }],
  });
}
async function catalogView() {
  show("catalog", [{ t: "已同步内容" }]);
  catPage = 1;
  $("filter").oninput = () => { catPage = 1; renderCatalog(); };
  document.querySelectorAll("#cat-filter .chip").forEach((c) => (c.onclick = () => { catKind = c.dataset.k; catPage = 1; renderCatalog(); }));
  $("catalog-table").innerHTML = `<div class="empty"><span class="spin"></span></div>`;
  const [idx, st] = await Promise.allSettled([api("/api/index.json"), api("/api/storage")]);
  if (idx.status === "rejected") throw idx.reason;
  const data = idx.value;
  catalogItems = data.images || [];
  $("catalog-note").textContent = data.source === "history" ? "主仓库不支持列出仓库，以下按任务记录生成。" : "";
  const nTags = catalogItems.reduce((a, it) => a + it.tags.length, 0);
  const s = st.status === "fulfilled" ? st.value : {};
  let tiles = `<div class="stat"><div class="k">内容</div><div class="v">${catalogItems.length}<small>项</small></div><div class="sub">共 ${nTags} 个标签</div></div>` +
    `<div class="stat"><div class="k">拉取地址</div><div class="mono small">${esc(data.mirror || "—")}</div><div class="sub">${data.layout === "flat" ? "flat 布局（仓库名压平）" : "保留多级路径"}</div></div>`;
  if (s.registry_dir) {
    const pct = s.registry_total ? Math.round(((s.registry_total - s.registry_free) / s.registry_total) * 100) : 0;
    tiles += `<div class="stat"><div class="k">自带仓库占用</div><div class="v">${esc(human(s.registry_bytes))}</div><div class="meter"><i class="w0 ${pct > 90 ? "bad" : pct > 75 ? "warn" : ""}" data-w="${pct}"></i></div><div class="sub">磁盘已用 ${pct}% · 剩余 ${esc(human(s.registry_free))}</div></div>`;
  } else if (s.synced_bytes) {
    tiles += `<div class="stat"><div class="k">同步内容合计</div><div class="v">${esc(human(s.synced_bytes))}</div><div class="sub">按任务记录统计，未去重</div></div>`;
  }
  if (s.data_total) tiles += `<div class="stat"><div class="k">数据卷剩余</div><div class="v">${esc(human(s.data_free))}</div><div class="sub">任务记录与临时文件</div></div>`;
  $("storage-stats").innerHTML = tiles;
  $("storage-stats").querySelectorAll("[data-w]").forEach((el) => (el.style.width = el.dataset.w + "%"));
  renderCatalog();
}

// ---------- 订阅 ----------
let subList = [];
const INTERVAL = { "1h": "每小时", "6h": "每 6 小时", "12h": "每 12 小时", "1d": "每天", "7d": "每周", "30d": "每 30 天" };
function intervalMs(s) {
  const m = String(s).match(/^(\d+)([hdm])$/);
  return m ? +m[1] * { m: 60e3, h: 3600e3, d: 86400e3 }[m[2]] : 0;
}
function subStatus(s) {
  if (s.disabled) return `<span class="pill">已停用</span>`;
  if (!s.last_run) return `<span class="pill">等待首次检查</span>`;
  return s.last_error ? `<span class="pill bad">出错</span>` : `<span class="pill ok">正常</span>`;
}
async function subsView() {
  show("subs", [{ t: "订阅" }]);
  const load = async () => {
    subList = (await api("/api/subscriptions")).subscriptions || [];
    if (!subList.length) {
      $("subs-list").innerHTML = emptyState("refresh", "还没有订阅", "订阅一个镜像仓库后，新版本发布时会自动同步；也可以定时刷新 latest 这类会变化的标签。",
        isAdmin() ? `<button class="btn primary" id="sub-add-2">添加订阅</button>` : "");
      if ($("sub-add-2")) $("sub-add-2").onclick = () => openSubForm(null);
      return;
    }
    $("subs-list").innerHTML = subList.map((s, i) => {
      const content = s.mode === "track"
        ? `<code>${esc(s.source)}</code> 中符合 <code>${esc(s.match)}</code>${s.exclude ? `（排除 <code>${esc(s.exclude)}</code>）` : ""} 的最新 ${s.keep} 个标签${s.prune ? "，并清理更旧的" : ""}`
        : items(s.items).slice(0, 4).map((x) => `<code>${esc(x)}</code>`).join(" ") + (items(s.items).length > 4 ? ` 等 ${items(s.items).length} 项` : "");
      const next = s.last_run && !s.disabled ? new Date(new Date(s.last_run).getTime() + intervalMs(s.interval)) : null;
      const last = s.last_run ? `上次检查 ${esc(ago(s.last_run))}` + (next ? ` · 下次约 ${esc(fmtTime(next.toISOString()).slice(5))}` : "") : "";
      const msg = s.last_error ? `<span class="bad">${esc(s.last_error)}</span>` : esc((s.last_msg || "").split("\n")[0]);
      const jobs = (s.last_jobs || []).map((id) => `<a href="#/jobs/${id}">#${id}</a>`).join(" ");
      return `<div class="list-row ${s.disabled ? "off" : ""}"><div class="main-col"><div class="title">${esc(s.name)} <span class="pill">${s.mode === "track" ? "跟踪新版本" : "定时同步"}</span>${subStatus(s)}</div>` +
        `<div class="desc">${content}</div><div class="sub">${esc(INTERVAL[s.interval] || "每 " + s.interval)}${last ? " · " + last : ""}${msg ? " · " + msg : ""}${jobs ? " · 任务 " + jobs : ""}</div></div>` +
        (isAdmin() ? `<div class="ops"><button class="btn sm" data-run="${i}">立即检查</button><button class="btn sm" data-edit="${i}">编辑</button><button class="btn danger-ghost sm" data-del="${i}">删除</button></div>` : "") + `</div>`;
    }).join("");
    $("subs-list").querySelectorAll("[data-run]").forEach((b) => b.addEventListener("click", async () => {
      const s = subList[+b.dataset.run];
      try {
        await post(`/api/subscriptions/${encodeURIComponent(s.id)}/run`);
        toast(`正在检查「${s.name}」，完成后这里会更新`);
        b.disabled = true;
        b.innerHTML = `<span class="spin"></span>检查中`;
      } catch (e) { fail(e); }
    }));
    $("subs-list").querySelectorAll("[data-edit]").forEach((b) => b.addEventListener("click", () => openSubForm(subList[+b.dataset.edit])));
    $("subs-list").querySelectorAll("[data-del]").forEach((b) => b.addEventListener("click", async () => {
      const s = subList[+b.dataset.del];
      if (!(await confirmDialog(`删除订阅「${s.name}」？已同步的内容不会被删除。`, { ok: "删除", danger: true }))) return;
      try { await api(`/api/subscriptions/${encodeURIComponent(s.id)}`, { method: "DELETE" }); toast("已删除"); load(); } catch (e) { fail(e); }
    }));
  };
  await load();
  every(8000, () => { if ($("modal").hidden) load().catch(() => {}); });
}
$("sub-add").addEventListener("click", () => openSubForm(null));
function subMode() { return $("sub-form").querySelector("input[name=mode]:checked").value; }
function applySubMode() {
  const mode = subMode();
  $("sub-form").querySelectorAll(".track").forEach((el) => (el.hidden = mode !== "track"));
  $("sub-form").querySelectorAll(".refresh").forEach((el) => (el.hidden = mode !== "refresh"));
}
$("sub-form").querySelectorAll("input[name=mode]").forEach((r) => r.addEventListener("change", applySubMode));
function openSubForm(s) {
  const f = $("sub-form");
  f.reset();
  $("sf-preview-out").innerHTML = "";
  const v = s || { mode: "track", interval: "1d", keep: 3, multi_arch: true };
  const sel = f.elements.interval;
  if (![...sel.options].some((o) => o.value === v.interval)) sel.add(new Option("每 " + v.interval, v.interval));
  for (const el of f.elements) {
    if (!el.name) continue;
    if (el.type === "radio") el.checked = el.value === v[el.name];
    else if (el.type === "checkbox") el.checked = !!v[el.name];
    else el.value = v[el.name] ?? "";
  }
  applySubMode();
  openModal({
    title: s ? `编辑订阅：${s.name}` : "添加订阅", body: f,
    buttons: [
      { text: "预览会同步的标签", left: true, onClick: async () => { await previewSub(); return false; } },
      { text: "取消" },
      {
        text: "保存", kind: "primary", onClick: async () => {
          await api(s ? `/api/subscriptions/${encodeURIComponent(s.id)}` : "/api/subscriptions", { method: s ? "PUT" : "POST", body: JSON.stringify(formSub()) });
          toast(s ? "已保存" : "已添加，一分钟内开始首次检查");
          setTimeout(route, 0);
        },
      },
    ],
  });
}
function formSub() {
  const s = { mode: subMode() };
  for (const el of $("sub-form").elements) {
    if (!el.name || el.type === "radio") continue;
    s[el.name] = el.type === "checkbox" ? el.checked : el.type === "number" ? Number(el.value || 0) : el.value.trim();
  }
  return s;
}
async function previewSub() {
  if (subMode() !== "track") { $("sf-preview-out").innerHTML = `<div class="muted">定时同步在每次检查时比较上游与目标仓库的摘要，有变化才同步。</div>`; return; }
  $("sf-preview-out").innerHTML = '<div class="muted">正在读取上游标签……</div>';
  try {
    const r = await post("/api/subscriptions/preview", formSub());
    $("sf-preview-out").innerHTML = r.tags.length ? `<div class="ok">✓ 会同步 <code>${esc(r.source)}</code> 的：${r.tags.map((t) => `<span class="tag">${esc(t)}</span>`).join("")}</div>` : '<div class="bad">✗ 上游没有符合规则的标签</div>';
  } catch (e) { $("sf-preview-out").innerHTML = `<div class="bad">✗ ${esc(e.message)}</div>`; }
}

// ---------- 目标仓库 ----------
const TYPE = { huawei: "华为云 SWR", aliyun: "阿里云 ACR", tencent: "腾讯云 TCR", harbor: "Harbor", generic: "通用仓库" };
const TYPE_INFO = {
  huawei: { placeholder: "swr.cn-east-3.myhuaweicloud.com", layout: "nested", publicText: "同步后设为公开（需要 AK/SK）",
    hint: "可以只填 AK/SK：登录密码由 AK/SK 自动计算，并用于把同步的仓库设为公开。命名空间即 SWR 组织，需先在控制台创建。" },
  aliyun: { placeholder: "registry.cn-hangzhou.aliyuncs.com", layout: "flat",
    hint: "用户名是阿里云账号全名，密码是在 ACR 控制台设置的固定密码。个人版不支持多级仓库名，请用 flat；在命名空间设置中开启「自动创建仓库」，并把默认仓库类型设为公开。企业版可以改用 nested。" },
  tencent: { placeholder: "ccr.ccs.tencentyun.com", layout: "flat",
    hint: "个人版地址为 ccr.ccs.tencentyun.com，用户名是腾讯云账号 ID；命名空间需先在控制台创建。个人版请用 flat；企业版（*.tencentcloudcr.com）可以改用 nested。" },
  harbor: { placeholder: "harbor.example.com", layout: "nested", publicText: "自动创建的项目设为公开",
    hint: "命名空间填 Harbor 项目名。项目不存在时会自动创建（需要创建项目的权限；robot 账号请先在 Harbor 中建好项目）。" },
  generic: { placeholder: "registry:5000 或 192.168.1.10:5000", layout: "nested",
    hint: "registry:2 等标准 OCI 仓库。compose 内部的服务名（如 registry:5000）会按浏览器访问的地址推算客户端地址。" },
};
let targetList = [];
function checksHTML(checks) {
  return (checks || []).map((c) => {
    const cls = c.ok ? "ok" : c.warn ? "warn" : "bad";
    return `<div class="${cls}">${c.ok ? "✓" : c.warn ? "!" : "✗"} ${esc(c.name)}：${esc(c.detail)}</div>`;
  }).join("");
}
async function targetsView() {
  show("targets", [{ t: "管理" }, { t: "目标仓库" }]);
  targetList = (await api("/api/targets")).targets || [];
  if (!targetList.length) {
    $("targets-list").innerHTML = emptyState("empty", "还没有目标仓库", "同步的内容推送到这里，客户端也从这里拉取。", `<button class="btn primary" id="target-add-2">添加目标仓库</button>`);
    $("target-add-2").onclick = () => openTargetForm(null);
    return;
  }
  $("targets-list").innerHTML = targetList.map((t, i) =>
    `<div class="list-row ${t.disabled ? "off" : ""}"><div class="order"><button class="icon-btn" data-up="${i}" ${i === 0 ? "disabled" : ""} aria-label="上移">${icon("up")}</button><button class="icon-btn" data-down="${i}" ${i === targetList.length - 1 ? "disabled" : ""} aria-label="下移">${icon("down")}</button></div>` +
    `<div class="main-col"><div class="title">${esc(t.name)} ${t.primary ? '<span class="pill primary">主仓库</span>' : t.disabled ? '<span class="pill">已停用</span>' : '<span class="pill">复制目标</span>'}</div>` +
    `<div class="desc">${esc(TYPE[t.type] || t.type)} · <code>${esc(t.registry)}/${esc(t.namespace)}</code> · ${t.layout === "flat" ? "flat 布局" : "多级路径"}${t.plain_http ? " · HTTP" : ""}</div>` +
    `<div class="sub">客户端地址 <code>${esc(t.mirror)}</code></div><div class="checks" id="tt-${i}"></div></div>` +
    `<div class="ops"><button class="btn sm" data-test="${i}">测试连接</button><button class="btn sm" data-edit="${i}">编辑</button><button class="btn danger-ghost sm" data-del="${i}">删除</button></div></div>`).join("");
  const order = async (i, j) => {
    const ids = targetList.map((x) => x.id);
    [ids[i], ids[j]] = [ids[j], ids[i]];
    try { await post("/api/targets/order", { ids }); await refreshConfig(); toast("顺序已调整"); targetsView(); } catch (e) { fail(e); }
  };
  $("targets-list").querySelectorAll("[data-up]").forEach((b) => b.addEventListener("click", () => order(+b.dataset.up, +b.dataset.up - 1)));
  $("targets-list").querySelectorAll("[data-down]").forEach((b) => b.addEventListener("click", () => order(+b.dataset.down, +b.dataset.down + 1)));
  $("targets-list").querySelectorAll("[data-test]").forEach((b) => b.addEventListener("click", async () => {
    const i = +b.dataset.test, out = $("tt-" + i);
    out.innerHTML = `<div class="muted">正在测试……</div>`;
    try {
      const r = await post(`/api/targets/${encodeURIComponent(targetList[i].id)}/test`);
      out.innerHTML = (r.ok ? `<div class="ok"><strong>连接正常</strong></div>` : `<div class="bad"><strong>有问题</strong></div>`) + checksHTML(r.checks);
    } catch (e) { out.innerHTML = `<div class="bad">✗ ${esc(e.message)}</div>`; }
  }));
  $("targets-list").querySelectorAll("[data-edit]").forEach((b) => b.addEventListener("click", () => openTargetForm(targetList[+b.dataset.edit])));
  $("targets-list").querySelectorAll("[data-del]").forEach((b) => b.addEventListener("click", async () => {
    const t = targetList[+b.dataset.del];
    if (!(await confirmDialog(`删除目标仓库「${t.name}」？已同步到该仓库的内容不会被删除。`, { ok: "删除", danger: true }))) return;
    try { await api(`/api/targets/${encodeURIComponent(t.id)}`, { method: "DELETE" }); await refreshConfig(); toast("已删除"); targetsView(); } catch (e) { fail(e); }
  }));
}
$("target-add").addEventListener("click", () => openTargetForm(null));
function targetType() { const r = $("target-form").querySelector("input[name=type]:checked"); return r ? r.value : "generic"; }
function applyTypeDefaults(keepLayout) {
  const type = targetType();
  const info = TYPE_INFO[type] || TYPE_INFO.generic;
  $("tf-registry").placeholder = info.placeholder;
  if (!keepLayout) $("tf-layout").value = info.layout;
  $("tf-hint").textContent = info.hint;
  $("target-form").querySelectorAll(".hw").forEach((el) => (el.hidden = type !== "huawei"));
  $("tf-public-label").hidden = !info.publicText;
  if (info.publicText) $("tf-public-text").textContent = info.publicText;
}
$("target-form").querySelectorAll("input[name=type]").forEach((r) => r.addEventListener("change", () => applyTypeDefaults(false)));
function formTarget(editing) {
  const t = { type: targetType() };
  for (const el of $("target-form").elements) {
    if (!el.name || el.type === "radio") continue;
    t[el.name] = el.type === "checkbox" ? el.checked : el.value.trim();
  }
  if (t.type !== "huawei") { t.ak = ""; t.sk = ""; }
  if (editing) t.id = editing;
  return t;
}
function openTargetForm(t) {
  const f = $("target-form");
  f.reset();
  $("tf-checks").innerHTML = "";
  const v = t || { type: "aliyun", public: true };
  for (const el of f.elements) {
    if (!el.name) continue;
    if (el.type === "radio") el.checked = el.value === v.type;
    else if (el.type === "checkbox") el.checked = !!v[el.name];
    else if (el.type !== "password") el.value = v[el.name] ?? "";
  }
  $("tf-password").placeholder = t && t.has_password ? "已保存，留空不修改" : "";
  $("tf-sk").placeholder = t && t.has_sk ? "已保存，留空不修改" : "";
  f.querySelector("details.adv").open = !!(t && (t.plain_http || t.insecure || t.public_registry || t.disabled));
  applyTypeDefaults(!!t);
  const editing = t ? t.id : null;
  openModal({
    title: t ? `编辑目标仓库：${t.name}` : "添加目标仓库", body: f,
    buttons: [
      {
        text: "测试连接", left: true, onClick: async () => {
          $("tf-checks").innerHTML = '<div class="muted">正在测试……</div>';
          try {
            const r = await post("/api/targets/test", formTarget(editing));
            $("tf-checks").innerHTML = checksHTML(r.checks);
          } catch (e) { $("tf-checks").innerHTML = `<div class="bad">✗ ${esc(e.message)}</div>`; }
          return false;
        },
      },
      { text: "取消" },
      {
        text: "保存", kind: "primary", onClick: async () => {
          await api(editing ? `/api/targets/${encodeURIComponent(editing)}` : "/api/targets", { method: editing ? "PUT" : "POST", body: JSON.stringify(formTarget(editing)) });
          await refreshConfig();
          toast("已保存");
          setTimeout(targetsView, 0);
        },
      },
    ],
  });
}

// ---------- 同步策略 ----------
function fillForm(form, v) {
  for (const el of form.elements) {
    if (!el.name || !(el.name in v)) continue;
    if (el.type === "checkbox") el.checked = !!v[el.name];
    else if (el.tagName === "TEXTAREA" && Array.isArray(v[el.name])) el.value = v[el.name].join("\n");
    else el.value = v[el.name] ?? "";
  }
}
function readForm(form) {
  const v = {};
  for (const el of form.elements) {
    if (!el.name) continue;
    if (el.type === "checkbox") v[el.name] = el.checked;
    else if (el.type === "number") v[el.name] = Number(el.value || 0);
    else if (el.tagName === "TEXTAREA") v[el.name] = el.value.split("\n").map((x) => x.trim()).filter(Boolean);
    else v[el.name] = el.value.trim();
  }
  return v;
}
async function policyView() {
  show("policy", [{ t: "管理" }, { t: "同步策略" }]);
  const st = await api("/api/settings");
  fillForm($("policy-form"), st.policy);
  $("policy-try-out").innerHTML = "";
}
$("policy-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  try { await api("/api/settings", { method: "PUT", body: JSON.stringify({ policy: readForm(e.target) }) }); toast("同步策略已保存"); } catch (err) { fail(err); }
});
const ACTION = { allow: ["ok", "直接同步"], allow_admin: ["warn", "提交令牌需审批"], approve: ["warn", "需要审批"], deny: ["bad", "禁止"] };
$("policy-try-btn").addEventListener("click", async () => {
  const input = $("policy-try").value.trim();
  if (!input) return $("policy-try").focus();
  try {
    const r = await post("/api/settings/policy/check", { policy: readForm($("policy-form")), input });
    $("policy-try-out").innerHTML = (r.results || []).map((x) => {
      const a = ACTION[x.action] || ["", x.action];
      return `<div><span class="mono">${esc(x.item)}</span><span class="pill ${a[0]}">${a[1]}</span></div>` + (x.rule ? `<div class="muted small">命中规则 <code>${esc(x.rule)}</code></div>` : "");
    }).join("") + (r.skipped || []).map((s) => `<div class="bad small">${esc(s)}</div>`).join("");
  } catch (e) { fail(e); }
});

// ---------- 安全扫描 ----------
async function securityView() {
  show("security", [{ t: "管理" }, { t: "安全扫描" }]);
  const [st, jobsR] = await Promise.all([api("/api/settings"), api("/api/jobs?limit=500")]);
  fillForm($("scan-form"), st.scan);
  $("scanner-info").textContent = st.scanner ? `Trivy ${st.scanner}` : "镜像中没有 Trivy，无法扫描";
  const rows = [];
  for (const j of jobsR.jobs) {
    for (const r of j.results || []) if (r.scan) rows.push({ j, r });
  }
  $("scan-list").innerHTML = rows.length ? `<div class="table-wrap"><table><thead><tr><th>镜像</th><th>漏洞</th><th>任务</th><th class="hide-sm">时间</th></tr></thead><tbody>` +
    rows.slice(0, 100).map(({ j, r }) => `<tr><td class="mono">${esc(r.item)}</td><td>${r.scan.error ? `<span class="bad small">${esc(r.scan.error)}</span>` : vulChips(r.scan.counts)}</td>` +
      `<td><a href="#/jobs/${j.id}">#${j.id}</a></td><td class="hide-sm small muted nowrap">${esc(ago(j.finished_at))}</td></tr>`).join("") + `</tbody></table></div>`
    : emptyState("shield", "还没有扫描结果", "开启漏洞扫描后，新同步的镜像会出现在这里。");
}
$("scan-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  try { await api("/api/settings", { method: "PUT", body: JSON.stringify({ scan: readForm(e.target) }) }); toast("已保存"); } catch (err) { fail(err); }
});

// ---------- 通知与监控 ----------
const EVENT = { failed: "同步失败", succeeded: "同步成功", approval: "等待审批", vuln: "发现漏洞", subscription: "订阅" };
const HOOK = { wecom: "企业微信", dingtalk: "钉钉", feishu: "飞书", webhook: "通用 Webhook" };
const HOOK_HINT = {
  wecom: "群聊 → 右上角「…」→ 群机器人 → 添加，复制 Webhook 地址。",
  dingtalk: "群设置 → 机器人 → 自定义。安全设置选择「加签」时把密钥填在下面；选择「自定义关键词」时关键词可以填「同步」。",
  feishu: "群设置 → 群机器人 → 自定义机器人。开启「签名校验」时把密钥填在下面。",
  webhook: "以 POST 发送 JSON（event、title、lines、url、job 等字段）。填写密钥时带 X-Swr-Mirror-Signature: sha256=<HMAC>。",
};
let hooks = [];
async function notifyView() {
  show("notify", [{ t: "管理" }, { t: "通知与监控" }]);
  const st = await api("/api/settings");
  hooks = st.notify || [];
  renderHooks();
  const url = (config.origin || location.origin) + "/metrics";
  $("metrics-url").textContent = url;
  const u = new URL(url);
  setCode($("scrape-config"), `# prometheus.yml\nscrape_configs:\n  - job_name: swr-mirror\n    scheme: ${u.protocol.replace(":", "")}\n    static_configs:\n      - targets: ["${u.host}"]` +
    (config.read_auth ? `\n    authorization:\n      credentials: <令牌>   # 开启了 READ_AUTH` : ""));
}
function renderHooks() {
  if (!hooks.length) {
    $("hooks-list").innerHTML = emptyState("bell", "还没有通知渠道", "同步失败、等待审批、发现漏洞时推送到群里。", `<button class="btn primary" id="hook-add-2">添加通知</button>`);
    $("hook-add-2").onclick = () => openHookForm(-1);
    return;
  }
  $("hooks-list").innerHTML = hooks.map((w, i) =>
    `<div class="list-row ${w.disabled ? "off" : ""}"><div class="main-col"><div class="title">${esc(w.name)} <span class="pill">${esc(HOOK[w.type] || w.type)}</span>${w.disabled ? '<span class="pill">已停用</span>' : ""}</div>` +
    `<div class="desc"><code>${esc(w.url_hint)}</code>${w.has_secret ? " · 已加签" : ""}</div><div class="sub">${(w.events || []).map((e) => esc(EVENT[e] || e)).join("、")}</div></div>` +
    `<div class="ops"><button class="btn sm" data-test="${i}">发送测试</button><button class="btn sm" data-edit="${i}">编辑</button><button class="btn danger-ghost sm" data-del="${i}">删除</button></div></div>`).join("");
  $("hooks-list").querySelectorAll("[data-test]").forEach((b) => b.addEventListener("click", async () => {
    const w = hooks[+b.dataset.test];
    try { await post("/api/settings/notify/test", { id: w.id, type: w.type, name: w.name, events: w.events }); toast("测试消息已发送，请到群里查看"); } catch (e) { fail(e); }
  }));
  $("hooks-list").querySelectorAll("[data-edit]").forEach((b) => b.addEventListener("click", () => openHookForm(+b.dataset.edit)));
  $("hooks-list").querySelectorAll("[data-del]").forEach((b) => b.addEventListener("click", async () => {
    const i = +b.dataset.del, w = hooks[i];
    if (!(await confirmDialog(`删除通知「${w.name}」？`, { ok: "删除", danger: true }))) return;
    await saveHooks(hooks.filter((_, j) => j !== i)).then(() => toast("已删除")).catch(fail);
  }));
}
async function saveHooks(list) {
  const r = await api("/api/settings", { method: "PUT", body: JSON.stringify({ notify: list }) });
  hooks = r.notify || [];
  renderHooks();
}
$("hook-add").addEventListener("click", () => openHookForm(-1));
function hookType() { return $("hook-form").querySelector("input[name=type]:checked").value; }
$("hook-form").querySelectorAll("input[name=type]").forEach((r) => r.addEventListener("change", () => ($("hf-hint").textContent = HOOK_HINT[hookType()])));
function formHook(i) {
  const f = $("hook-form");
  const w = { type: hookType(), name: f.elements.name.value.trim(), url: f.elements.url.value.trim(), secret: f.elements.secret.value.trim(), disabled: f.elements.disabled.checked, events: [] };
  $("hf-events").querySelectorAll("input").forEach((el) => { if (el.checked) w.events.push(el.value); });
  if (i >= 0) w.id = hooks[i].id;
  return w;
}
function openHookForm(i) {
  const f = $("hook-form");
  f.reset();
  $("hf-msg").innerHTML = "";
  const w = i >= 0 ? hooks[i] : { type: "wecom", events: ["failed", "approval", "vuln", "subscription"] };
  f.querySelectorAll("input[name=type]").forEach((r) => (r.checked = r.value === w.type));
  f.elements.name.value = w.name || "";
  f.elements.disabled.checked = !!w.disabled;
  $("hf-url").placeholder = i >= 0 ? `已保存（${w.url_hint}），留空不修改` : "https://…";
  $("hf-secret").placeholder = i >= 0 && w.has_secret ? "已保存，留空不修改" : "";
  $("hf-events").querySelectorAll("input").forEach((el) => (el.checked = (w.events || []).includes(el.value)));
  $("hf-hint").textContent = HOOK_HINT[w.type];
  openModal({
    title: i >= 0 ? `编辑通知：${w.name}` : "添加通知", body: f,
    buttons: [
      {
        text: "发送测试消息", left: true, onClick: async () => {
          $("hf-msg").innerHTML = '<div class="muted">发送中……</div>';
          try { await post("/api/settings/notify/test", formHook(i)); $("hf-msg").innerHTML = '<div class="ok">✓ 已发送，请到群里查看</div>'; }
          catch (e) { $("hf-msg").innerHTML = `<div class="bad">✗ ${esc(e.message)}</div>`; }
          return false;
        },
      },
      { text: "取消" },
      {
        text: "保存", kind: "primary", onClick: async () => {
          const list = hooks.slice();
          if (i >= 0) list[i] = formHook(i); else list.push(formHook(i));
          await saveHooks(list); // 其他渠道原样提交（地址、密钥留空表示沿用）
          toast("已保存");
        },
      },
    ],
  });
}

// ---------- 客户端 ----------
function clientView() {
  show("client", [{ t: "客户端" }]);
  const origin = config.origin || location.origin;
  setCode($("client-env"),
    `# Linux / macOS\nexport SWR_MIRROR_SERVER=${origin}\nexport SWR_MIRROR_TOKEN=<提交令牌>   # 只有提交同步需要\n\n` +
    `# Windows PowerShell\n$env:SWR_MIRROR_SERVER = "${origin}"`);
  const dl = config.downloads || [];
  $("downloads").innerHTML = dl.length ? dl.map((f) => `<a href="/dl/${esc(f)}">${esc(f.replace(/^swr-mirror-/, ""))}</a>`).join("") : `<span class="muted small">镜像中没有附带客户端，可从项目 Releases 下载</span>`;
  $("client-install").hidden = !dl.length;
  if (dl.length) setCode($("client-install"),
    `# Linux（arm64 机器把 amd64 换成 arm64）\ncurl -fL -o /usr/local/bin/swr-mirror ${origin}/dl/swr-mirror-linux-amd64\nchmod +x /usr/local/bin/swr-mirror\n\n` +
    `# Windows PowerShell\ncurl.exe -fL -o swr-mirror.exe ${origin}/dl/swr-mirror-windows-amd64.exe`);
  const reg = config.registry || "";
  $("insecure-card").hidden = !config.plain_http;
  if (config.plain_http) {
    $("insecure").innerHTML = `<p class="small">镜像仓库 <code>${esc(reg)}</code> 使用 HTTP。Docker 默认只允许 localhost 走 HTTP，其他机器需要在 <code>/etc/docker/daemon.json</code> 中加入后重启 Docker：</p><pre class="code" id="insecure-json"></pre>` +
      `<p class="muted small">containerd / Kubernetes 节点同样需要配置；正式使用建议在仓库前加一层 HTTPS 反向代理。</p>`;
    setCode($("insecure-json"), JSON.stringify({ "insecure-registries": [reg] }, null, 2));
  }
}

// ---------- 启动 ----------
window.addEventListener("hashchange", route);
(async () => {
  await refreshConfig();
  await route();
  refreshBadges();
  setInterval(refreshBadges, 15000);
})();
