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
  for (const v of ["home", "job", "catalog", "client"]) $("view-" + v).hidden = v !== view;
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
  $("mirror").textContent = c.mirror;
}).catch(() => {}).finally(route);
