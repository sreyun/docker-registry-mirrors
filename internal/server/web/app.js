"use strict";
// swr-mirror 同步服务页面：无依赖，所有来自服务端的文本都先转义再渲染。

const $ = (id) => document.getElementById(id);
const KIND = { image: "镜像", hf: "HF 模型", file: "文件", model: "Ollama" };
const STATUS = { queued: "排队中", running: "同步中", succeeded: "成功", failed: "失败", canceled: "已取消" };
let config = {};
let timer = null;

// ---------- 通用 ----------
function esc(s) {
  return String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
}
function token() { return localStorage.getItem("swr-mirror-token") || ""; }
async function api(path, opts = {}) {
  const headers = Object.assign({}, opts.headers || {});
  if (token()) headers["Authorization"] = "Bearer " + token();
  if (opts.body) headers["Content-Type"] = "application/json";
  const resp = await fetch(path, Object.assign({}, opts, { headers }));
  let data = null;
  try { data = await resp.json(); } catch (e) { /* 非 JSON */ }
  if (!resp.ok) throw new Error((data && data.error) || "HTTP " + resp.status);
  return data;
}
function fmtTime(s) {
  if (!s) return "";
  const d = new Date(s);
  const p = (n) => String(n).padStart(2, "0");
  return `${d.getMonth() + 1}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}
function badge(status) {
  return `<span class="badge s-${esc(status)}">${esc(STATUS[status] || status)}</span>`;
}
function copyButton(text) {
  const b = document.createElement("button");
  b.className = "secondary copy";
  b.textContent = "复制";
  b.addEventListener("click", (e) => {
    e.stopPropagation();
    navigator.clipboard.writeText(text).then(() => { b.textContent = "已复制"; setTimeout(() => (b.textContent = "复制"), 1500); });
  });
  return b;
}

// ---------- Markdown（同步结果）：只支持同步脚本用到的语法 ----------
function inline(s) {
  // s 已转义；先取出行内代码，避免其中的符号被当成链接或粗体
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
      if (/^```/.test(line)) { html += `<pre><code>${esc(code.join("\n"))}</code></pre>`; inCode = false; code = []; }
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
  if (inCode) html += `<pre><code>${esc(code.join("\n"))}</code></pre>`;
  flushPara(); closeList();
  return html;
}

// ---------- 页面 ----------
function show(view) {
  for (const v of ["home", "job", "catalog", "targets", "client"]) $("view-" + v).hidden = v !== view;
  document.querySelectorAll("[data-nav]").forEach((a) => a.classList.toggle("active", a.dataset.nav === (view === "job" ? "home" : view)));
}

async function loadJobs() {
  try {
    const data = await api("/api/jobs?limit=100");
    const tb = $("jobs");
    tb.innerHTML = "";
    for (const j of data.jobs) {
      const tr = document.createElement("tr");
      tr.className = "link";
      tr.innerHTML = `<td>${j.id}</td><td>${esc(KIND[j.kind] || j.kind)}</td><td class="input">${esc(j.input).replace(/\n/g, "<br>")}</td><td>${badge(j.status)}</td><td class="muted">${fmtTime(j.created_at)}</td>`;
      tr.addEventListener("click", () => (location.hash = "#/jobs/" + j.id));
      tb.appendChild(tr);
    }
    if (!data.jobs.length) tb.innerHTML = `<tr><td colspan="5" class="muted">还没有任务</td></tr>`;
    $("jobs-msg").textContent = "";
    return data.jobs.some((j) => j.status === "queued" || j.status === "running");
  } catch (e) {
    $("jobs-msg").textContent = e.message;
    return false;
  }
}

async function home() {
  show("home");
  const tick = async () => {
    const active = await loadJobs();
    timer = setTimeout(tick, active ? 3000 : 15000);
  };
  await tick();
}

async function job(id) {
  show("job");
  let offset = 0;
  $("job-log").textContent = "";
  $("job-report").innerHTML = "";
  const tick = async () => {
    let j;
    try { j = await api("/api/jobs/" + id); } catch (e) { $("job-title").textContent = e.message; return; }
    $("job-title").textContent = `任务 #${j.id} · ${KIND[j.kind] || j.kind}`;
    $("job-status").outerHTML = `<span id="job-status">${badge(j.status)}</span>`;
    $("job-input").textContent = j.input;
    $("job-report").innerHTML = markdown(j.report) || `<p class="muted">${j.status === "queued" ? "排队中……" : "同步中，结果会显示在这里。"}</p>`;
    const active = j.status === "queued" || j.status === "running";
    $("job-cancel").hidden = !active;
    $("job-retry").hidden = active;
    try {
      const lg = await api(`/api/jobs/${id}/log?offset=${offset}`);
      if (lg.offset < offset) $("job-log").textContent = ""; // 日志被重写
      if (lg.text) {
        $("job-log").textContent += lg.text;
        if ($("follow").checked) $("job-log").scrollTop = $("job-log").scrollHeight;
      }
      offset = lg.offset;
    } catch (e) { /* 日志读取失败不影响页面 */ }
    if (active) timer = setTimeout(tick, 2000);
  };
  $("job-cancel").onclick = async () => {
    try { await api(`/api/jobs/${id}/cancel`, { method: "POST" }); } catch (e) { alert(e.message); }
  };
  $("job-retry").onclick = async () => {
    try {
      const r = await api(`/api/jobs/${id}/retry`, { method: "POST" });
      location.hash = "#/jobs/" + r.jobs[0].id;
    } catch (e) { alert(e.message); }
  };
  await tick();
}

function pullCommand(it) {
  const tag = it.tags[0] || "latest";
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

let catalogItems = [];
function renderCatalog() {
  const kw = $("filter").value.trim().toLowerCase();
  const tb = $("catalog");
  tb.innerHTML = "";
  const hits = catalogItems.filter((it) => !kw || it.source.toLowerCase().includes(kw));
  for (const it of hits.slice(0, 500)) {
    const tr = document.createElement("tr");
    const tags = it.tags.slice(0, 6).map((t) => `<code>${esc(t)}</code>`).join("") + (it.tags.length > 6 ? ` <span class="muted">等 ${it.tags.length} 个</span>` : "");
    const cmd = pullCommand(it);
    tr.innerHTML = `<td>${esc(KIND[it.kind] || it.kind)}</td><td>${esc(it.source)}</td><td class="tags">${tags}</td><td class="cmd">${cmd ? `<code>${esc(cmd)}</code> ` : ""}</td>`;
    if (cmd) tr.lastChild.appendChild(copyButton(cmd));
    tb.appendChild(tr);
  }
  if (!hits.length) tb.innerHTML = `<tr><td colspan="4" class="muted">${catalogItems.length ? "没有匹配的内容" : "还没有同步内容"}</td></tr>`;
}
async function catalogView() {
  show("catalog");
  try {
    const data = await api("/api/index.json");
    catalogItems = data.images || [];
    $("catalog-note").textContent = `仓库 ${data.mirror}，共 ${catalogItems.length} 项` + (data.source === "history" ? "（目标仓库不支持列目录，按任务记录生成）" : "");
  } catch (e) {
    $("catalog-note").textContent = e.message;
  }
  renderCatalog();
}

function clientView() {
  show("client");
  const origin = config.origin || location.origin;
  $("client-env").textContent =
    `# Linux / macOS\nexport SWR_MIRROR_SERVER=${origin}\nexport SWR_MIRROR_TOKEN=<管理令牌>   # 只有提交同步请求需要\n\n` +
    `# Windows PowerShell\n$env:SWR_MIRROR_SERVER = "${origin}"`;
  const ul = $("downloads");
  ul.innerHTML = "";
  for (const f of config.downloads || []) {
    const li = document.createElement("li");
    li.innerHTML = `<a href="/dl/${esc(f)}">${esc(f)}</a>`;
    ul.appendChild(li);
  }
  const hasDl = (config.downloads || []).length > 0;
  if (!hasDl) ul.innerHTML = `<li class="muted">镜像中没有附带客户端，可从项目 Releases 下载</li>`;
  $("client-install").hidden = !hasDl;
  const arch = "amd64";
  $("client-install").textContent =
    `# Linux（arm64 机器把 amd64 换成 arm64）\ncurl -fL -o /usr/local/bin/swr-mirror ${origin}/dl/swr-mirror-linux-${arch}\nchmod +x /usr/local/bin/swr-mirror\n\n` +
    `# Windows PowerShell\ncurl.exe -fL -o swr-mirror.exe ${origin}/dl/swr-mirror-windows-amd64.exe`;
  const reg = config.registry || "";
  if (config.plain_http) {
    $("insecure").innerHTML = `<p>镜像仓库 <code>${esc(reg)}</code> 使用 HTTP。Docker 默认只允许 localhost 走 HTTP，其他机器需要在 <code>/etc/docker/daemon.json</code> 中加入后重启 Docker：</p>` +
      `<pre class="code">${esc(JSON.stringify({ "insecure-registries": [reg] }, null, 2))}</pre>` +
      `<p class="muted small">containerd / Kubernetes 节点同样需要配置；正式使用建议在仓库前加一层 HTTPS 反向代理。</p>`;
  } else {
    $("insecure-title").hidden = true;
    $("insecure").innerHTML = "";
  }
}

async function route() {
  clearTimeout(timer);
  const h = location.hash.replace(/^#/, "") || "/";
  let m;
  if ((m = h.match(/^\/jobs\/(\d+)$/))) return job(+m[1]);
  if (h === "/catalog") return catalogView();
  if (h === "/client") return clientView();
  if (h === "/targets") return targetsView();
  return home();
}

// ---------- 初始化 ----------
$("token").value = token();
$("token").addEventListener("change", (e) => { localStorage.setItem("swr-mirror-token", e.target.value.trim()); route(); });
$("filter").addEventListener("input", renderCatalog);
$("submit-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const input = $("input").value.trim();
  if (!input) return;
  const btn = e.submitter || document.querySelector("#submit-form button");
  btn.disabled = true;
  $("submit-msg").textContent = "提交中……";
  try {
    const r = await api("/api/jobs", { method: "POST", body: JSON.stringify({ input, multi_arch: $("multi").checked }) });
    $("input").value = "";
    $("submit-msg").textContent = `已提交 ${r.jobs.length} 个任务` + (r.skipped && r.skipped.length ? `；已跳过：${r.skipped.join("；")}` : "");
    if (r.jobs.length === 1) location.hash = "#/jobs/" + r.jobs[0].id;
    else loadJobs();
  } catch (err) {
    $("submit-msg").textContent = err.message;
  } finally {
    btn.disabled = false;
  }
});
window.addEventListener("hashchange", route);
api("/api/config").then((c) => {
  config = c;
  $("version").textContent = c.version;
  renderTargetLine();
}).catch(() => {}).finally(route);

// ---------- 目标仓库 ----------
const TYPE = { huawei: "华为云 SWR", aliyun: "阿里云 ACR", tencent: "腾讯云 TCR", harbor: "Harbor", generic: "通用仓库" };
const TYPE_INFO = {
  huawei: { placeholder: "swr.cn-east-3.myhuaweicloud.com", layout: "nested", publicText: "同步后设为公开（需要 AK/SK）",
    hint: "可以只填 AK/SK：登录密码由 AK/SK 自动计算，并用于把同步的仓库设为公开。命名空间即 SWR 组织，需先在控制台创建。" },
  aliyun: { placeholder: "registry.cn-hangzhou.aliyuncs.com", layout: "flat",
    hint: "用户名是阿里云账号全名，密码是在 ACR 控制台设置的固定密码。个人版不支持多级仓库名，请用 flat；在命名空间设置中开启「自动创建仓库」，并把默认仓库类型设为公开（否则拉取需要登录）。企业版可以改用 nested。" },
  tencent: { placeholder: "ccr.ccs.tencentyun.com", layout: "flat",
    hint: "个人版地址为 ccr.ccs.tencentyun.com，用户名是腾讯云账号 ID；命名空间需先在控制台创建。个人版不支持多级仓库名，请用 flat；企业版（*.tencentcloudcr.com）可以改用 nested。" },
  harbor: { placeholder: "harbor.example.com", layout: "nested", publicText: "自动创建的项目设为公开",
    hint: "命名空间填 Harbor 项目名。项目不存在时会自动创建（需要创建项目的权限；robot 账号请先在 Harbor 中建好项目）。" },
  generic: { placeholder: "registry:5000 或 192.168.1.10:5000", layout: "nested",
    hint: "registry:2 等标准 OCI 仓库。compose 内部的服务名（如 registry:5000）会按浏览器访问的地址推算客户端地址。" },
};
let targetList = [];
let editing = null; // 正在编辑的目标 ID；null 表示新增

function renderTargetLine() {
  const ts = config.targets || [];
  const el = $("target-line");
  if (!ts.length) {
    el.innerHTML = `<span class="bad">还没有配置目标仓库</span>，请先到 <a href="#/targets">目标仓库</a> 页面添加。`;
    return;
  }
  const p = ts.find((t) => t.primary) || ts[0];
  el.innerHTML = `主仓库：<code>${esc(p.mirror)}</code>（${esc(p.name)}）` +
    (ts.length > 1 ? `，同时复制到：${ts.filter((t) => !t.primary).map((t) => esc(t.name)).join("、")}` : "") +
    ` · <a href="#/targets">管理</a>`;
}

function checksHTML(checks) {
  return (checks || []).map((c) => {
    const cls = c.ok ? "ok" : c.warn ? "warn" : "bad";
    const mark = c.ok ? "✓" : c.warn ? "!" : "✗";
    return `<div class="${cls}">${mark} ${esc(c.name)}：${esc(c.detail)}</div>`;
  }).join("");
}

async function loadTargets() {
  try {
    const data = await api("/api/targets");
    targetList = data.targets || [];
    $("targets-msg").textContent = "";
  } catch (e) {
    targetList = [];
    $("targets-msg").textContent = e.message + (token() ? "" : "（请先在右上角填写管理令牌）");
  }
  const tb = $("targets");
  tb.innerHTML = "";
  targetList.forEach((t, i) => {
    const tr = document.createElement("tr");
    if (t.disabled) tr.className = "off";
    tr.innerHTML =
      `<td><button class="secondary copy" data-act="up" ${i === 0 ? "disabled" : ""}>↑</button><button class="secondary copy" data-act="down" ${i === targetList.length - 1 ? "disabled" : ""}>↓</button></td>` +
      `<td>${esc(t.name)} ${t.primary ? '<span class="badge primary">主仓库</span>' : ""}${t.disabled ? ' <span class="badge s-canceled">已停用</span>' : ""}</td>` +
      `<td>${esc(TYPE[t.type] || t.type)}</td>` +
      `<td><code>${esc(t.registry)}/${esc(t.namespace)}</code>${t.plain_http ? ' <span class="muted small">HTTP</span>' : ""}</td>` +
      `<td>${esc(t.layout)}</td>` +
      `<td><code>${esc(t.mirror)}</code></td>` +
      `<td class="ops"><button class="secondary" data-act="test">测试</button><button class="secondary" data-act="edit">编辑</button><button class="secondary" data-act="del">删除</button></td>`;
    tr.querySelectorAll("button").forEach((b) => b.addEventListener("click", () => targetAction(b.dataset.act, i)));
    tb.appendChild(tr);
  });
  if (!targetList.length) tb.innerHTML = `<tr><td colspan="7" class="muted">还没有目标仓库</td></tr>`;
}

async function targetAction(act, i) {
  const t = targetList[i];
  try {
    if (act === "up" || act === "down") {
      const ids = targetList.map((x) => x.id);
      const j = act === "up" ? i - 1 : i + 1;
      [ids[i], ids[j]] = [ids[j], ids[i]];
      await api("/api/targets/order", { method: "POST", body: JSON.stringify({ ids }) });
      await refreshConfig();
      return loadTargets();
    }
    if (act === "test") {
      $("target-test").innerHTML = `<div class="muted">正在测试 ${esc(t.name)}……</div>`;
      const r = await api(`/api/targets/${encodeURIComponent(t.id)}/test`, { method: "POST" });
      $("target-test").innerHTML = `<div><strong>${esc(t.name)}</strong>：${r.ok ? '<span class="ok">连接正常</span>' : '<span class="bad">有问题</span>'}</div>` + checksHTML(r.checks);
      return;
    }
    if (act === "edit") return openTargetForm(t);
    if (act === "del") {
      if (!confirm(`删除目标仓库「${t.name}」？已同步到该仓库的内容不会被删除。`)) return;
      await api(`/api/targets/${encodeURIComponent(t.id)}`, { method: "DELETE" });
      await refreshConfig();
      return loadTargets();
    }
  } catch (e) {
    alert(e.message);
  }
}

function applyTypeDefaults(type, keepLayout) {
  const info = TYPE_INFO[type] || TYPE_INFO.generic;
  $("tf-registry").placeholder = info.placeholder;
  if (!keepLayout) $("tf-layout").value = info.layout;
  $("tf-hint").textContent = info.hint;
  document.querySelectorAll("#target-form .hw").forEach((el) => (el.hidden = type !== "huawei"));
  $("tf-public-label").hidden = !info.publicText;
  if (info.publicText) $("tf-public-text").textContent = info.publicText;
}

function openTargetForm(t) {
  editing = t ? t.id : null;
  const f = $("target-form");
  f.reset();
  $("tf-checks").innerHTML = "";
  $("tf-msg").textContent = "";
  $("target-form-title").textContent = t ? `编辑：${t.name}` : "添加目标仓库";
  const v = t || { type: "aliyun", public: true };
  for (const el of f.elements) {
    if (!el.name) continue;
    if (el.type === "checkbox") el.checked = !!v[el.name];
    else if (el.type !== "password") el.value = v[el.name] ?? "";
  }
  if (!t) f.elements.public.checked = true;
  $("tf-password").placeholder = t && t.has_password ? "已保存，留空不修改" : "";
  $("tf-sk").placeholder = t && t.has_sk ? "已保存，留空不修改" : "";
  applyTypeDefaults(v.type, !!t);
  $("target-form-card").hidden = false;
  $("target-form-card").scrollIntoView({ behavior: "smooth" });
}

function formTarget() {
  const f = $("target-form");
  const t = {};
  for (const el of f.elements) {
    if (!el.name) continue;
    t[el.name] = el.type === "checkbox" ? el.checked : el.value.trim();
  }
  if (t.type !== "huawei") { t.ak = ""; t.sk = ""; }
  if (editing) t.id = editing;
  return t;
}

async function targetsView() {
  show("targets");
  $("target-test").innerHTML = "";
  await loadTargets();
}

async function refreshConfig() {
  try { config = await api("/api/config"); renderTargetLine(); } catch (e) { /* 忽略 */ }
}

$("target-add").addEventListener("click", () => openTargetForm(null));
$("tf-cancel").addEventListener("click", () => { $("target-form-card").hidden = true; });
$("tf-type").addEventListener("change", (e) => applyTypeDefaults(e.target.value, false));
$("tf-test").addEventListener("click", async () => {
  $("tf-checks").innerHTML = '<div class="muted">正在测试……</div>';
  try {
    const r = await api("/api/targets/test", { method: "POST", body: JSON.stringify(formTarget()) });
    $("tf-checks").innerHTML = checksHTML(r.checks);
  } catch (e) {
    $("tf-checks").innerHTML = `<div class="bad">✗ ${esc(e.message)}</div>`;
  }
});
$("target-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const t = formTarget();
  $("tf-msg").textContent = "保存中……";
  try {
    await api(editing ? `/api/targets/${encodeURIComponent(editing)}` : "/api/targets", { method: editing ? "PUT" : "POST", body: JSON.stringify(t) });
    $("target-form-card").hidden = true;
    await refreshConfig();
    await loadTargets();
  } catch (err) {
    $("tf-msg").textContent = err.message;
  }
});
