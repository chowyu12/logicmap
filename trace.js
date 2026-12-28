import { openAI } from "./ai.js";
import { stageView } from "./stage-view.js";
import { businessChart, flowHue } from "./business.js";
import { openCallers } from "./callers.js";
import { invoke } from "@tauri-apps/api/core";
import "./trace.css";

const esc = (value) =>
  String(value)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
const layer = document.createElement("div");
layer.id = "trace";
document.body.append(layer);
const q = (s) => layer.querySelector(s);
let generation = 0;
let routeFile = "";
// Scope memoized results to the current workspace snapshot. Coalesce
// double clicks, evict failures, and bound retained source excerpts.
const traces = new Map();
export function resetTraces() {
  routeFile = "";
  traces.clear();
  close();
}
function loadTrace(command, entry) {
  const key = JSON.stringify([command, entry]);
  if (traces.has(key)) return traces.get(key);
  const request = invoke(command, entry)
    .then((json) => {
      if (json.length > 4000000 && traces.get(key) === request)
        traces.delete(key);
      return JSON.parse(json);
    })
    .catch((error) => {
      if (traces.get(key) === request) traces.delete(key);
      throw error;
    });
  if (traces.size >= 8) traces.delete(traces.keys().next().value);
  traces.set(key, request);
  return request;
}
function close() {
  generation++;
  layer.replaceChildren();
  layer.onclick = null;
}
window.addEventListener(
  "keydown",
  (e) => {
    if (
      !document.querySelector("dialog[open]") &&
      !document.getElementById("callers") &&
      e.key === "Escape" &&
      layer.childElementCount
    ) {
      e.stopImmediatePropagation();
      close();
    }
  },
  true,
);
export async function openTrace(entry, fetchDeps = false) {
  if (fetchDeps) traces.clear();
  const id = ++generation;
  const fromAPI = !!entry.method;
  layer.innerHTML = `<header><strong>调用链</strong><button>返回${fromAPI ? "API 详情" : "函数图"}</button></header><p>${fetchDeps ? "正在按 go.mod 下载缺失依赖并重新追踪调用链…" : "正在本地解析工作区中的函数、客户端和服务注册…"}</p>`;
  q("button").onclick = close;
  try {
    const command = fromAPI ? "trace_api" : "trace_calls";
    const graph = await loadTrace(
      command,
      { ...entry, fetchDeps, httpConfig: routeFile },
    );
    if (fetchDeps) traces.clear();
    if (id === generation) render(graph, entry);
  } catch (error) {
    if (id === generation) {
      const message = document.createElement("p");
      message.textContent = String(error);
      layer.replaceChildren(q("header"), message);
      if (routeFile) {
        const reset = document.createElement("button");
        reset.textContent = "按源码分析";
        reset.onclick = () => { routeFile = ""; openTrace(entry); };
        layer.append(reset);
      }
    }
  }
}
function upstreamReport(http) {
  const u = http?.Route?.Upstream;
  if (!u) return "";
  const route = http.Route;
  return `<section class="upstreamReport">
    ${route.Guard ? `<b class="guard">${esc(route.Guard)}</b>` : ""}
    <div>${esc(u.Address)} → ${esc([u.Namespace, u.Service].filter(Boolean).join("/") || "待核实")}</div>
    ${u.Backend ? `<div>转发路径　${esc(u.Backend)}</div>` : ""}
    <small>${esc([u.Workload, u.Module, u.Revision].filter(Boolean).join(" · "))}</small>
    <div>${esc(http.Handler || u.Issue || http.Note)}</div>
    ${(http.Queries || []).map(q => `<details>
      <summary>${esc(q.Operation || "查询")} ${esc(q.Tables.join(q.Alternatives ? " 或 " : "、"))}</summary>
      <div>${esc(q.Path.join(" → "))}</div>
      ${[...(q.Rules || []).filter(s => s.startsWith("调用条件")), ...(q.Filters || []), q.Order, q.Pagination].filter(Boolean).map(s => `<div>${esc(s)}</div>`).join("")}
    </details>`).join("")}
  </section>`;
}
function httpEvidence(http) {
  if (!http) return "";
  return `<div class="dbReport"><strong>${esc(http.Service || "HTTP")} · ${esc(http.Handler || "未定位")}</strong><p>${esc(http.Note)}</p>${upstreamReport(http)}${http.Steps?.length ? `<details><summary>实现依据 · ${http.Steps.length} 处</summary><ul>${http.Steps.map((s) => `<li>${esc(s.Name)}<br>${esc(s.Path)} · L${s.Line}</li>`).join("")}</ul></details>` : ""}</div>`;
}
function frameworkReport(bindings) {
  if (!bindings?.length) return "";
  return `<details class="infraReport"><summary>框架依赖 · ${bindings.length} 处调用</summary>${bindings.map(d => `
    <div><b>${esc(d.Kind)} · ${esc(d.Instance)}${d.Candidate ? "（候选）" : ""}</b>
    <small>${esc(d.Module)}</small>
    <code>${esc(d.Field)}.${esc(d.Operation)}</code>
    <small>调用　${esc(d.Use.Path)} · L${d.Use.Line}</small>
    <small>注入　${esc(d.Init.Path)} · L${d.Init.Line}</small></div>`).join("")}</details>`;
}
function resourceReport(r) {
  if (r.System === "HTTP" && r.Address) return `<div class="dbReport"><code>${esc(r.Operation)} ${esc(r.Address)}</code></div>`;
  return `<div class="dbReport"><strong>${esc(r.System)} · ${esc(r.Operation)}</strong>
 ${r.Instance ? `<p>实例　${esc(r.Instance)}</p>` : ""}
 ${httpEvidence(r.HTTP)}
 ${r.Key ? `<p>键或路径　${esc(r.Key)}</p>` : ""}
 ${r.System === "Redis" && r.Key && (!r.Dynamic || r.Prefix) ? `<button data-redis-reverse>按 Redis ${r.Dynamic ? "前缀" : "Key"} 反查 API</button>` : ""}
 ${r.TTL ? `<p>过期参数　${esc(r.TTL)}</p>` : ""}
 <details><summary>查看访问路径</summary><ol>${r.Path.map((p) => `<li>${esc(p)}</li>`).join("")}</ol></details>
 <small>${esc(r.Site.Path)} · L${r.Site.Line}</small></div>`;
}
function databaseReport(db, reverse = true) {
  const group = (title, values) =>
    values?.length
      ? `<details><summary>${title} · ${values.length}</summary><ul>${values.map((v) => `<li>${esc(v)}</li>`).join("")}</ul></details>`
      : "";
  return `<div class="dbReport">
   ${db.Instance ? `<p>数据库实例　${esc(db.Instance)}</p>` : ""}
   ${db.Shard ? `<section class="shardLookup" data-source="${esc(db.ShardSource)}" data-path="${esc(JSON.stringify(db.Path))}">
   <b>分表定位</b>
   ${db.ShardSource ? `<button data-apollo-reverse>按配置项反查 API · ${esc(db.ShardSource)}</button>` : ""}
   <p>输入进入查询分支的数字串，多个值用逗号分隔。选择 Apollo 时可留空，仅核对配置来源。</p>
   <input aria-label="分表输入" maxlength="2000" placeholder="输入分表值">
   <select data-shard-mode aria-label="分表配置来源">
   <option value="offline">仅按源码分组</option>
   <option value="config">仅看本地 Apollo 配置</option>
   <option value="auto">自动发现 Apollo · 只读</option>
   <option value="file">本地映射文件</option>
   <option value="direct">直连 Apollo Config Service</option>
   <option value="apollo">只读 Apollo · default</option>
   <option value="combined">Apollo + 本地客户端快照</option>
   </select>
   <label data-config-env hidden>配置环境（可选）
    <input aria-label="本地配置环境" maxlength="64" placeholder="留空列出各环境，或输入环境名">
    仅查看本地配置文件，不连接 Apollo。
   </label>
   <label data-auto-env hidden>配置环境（可选）
    <input aria-label="自动发现环境" maxlength="64" placeholder="留空使用源码启动配置">
    仅在可信工作区使用。将请求下游模块配置中的地址，并使用同文件的签名设置。不会跨环境回退。
   </label>
   <label data-direct-profile hidden>本机配置名
    <input aria-label="Config Service 配置名" maxlength="64" value="apollo">
    只读获取当前下发配置，无法证明进程已刷新或 SQL 已执行。
   </label>
   <button data-shard>解析分表</button><output aria-live="polite"></output></section>` : ""}
   ${(reverse && !db.Shard ? db.Tables : []).map((name) => `<button data-db-reverse="${esc(name)}">按表反查 API · ${esc(name)}</button>`).join("")}
   ${db.Operation ? `<strong>${esc([db.Engine, db.Operation].filter(Boolean).join(" "))}</strong>` : ""}
 ${group("写入列", db.Writes)}
 ${db.Count ? "<p>统计符合条件的记录数，并查询明细</p>" : ""}
   ${db.Order ? `<p><b>排序</b> ${esc(db.Order)}</p>` : ""}
   ${db.Pagination ? `<p><b>分页</b> ${esc(db.Pagination)}</p>` : ""}
   ${(db.Rules || []).map((r) => `<p>${esc(r)}</p>`).join("")}
   ${group("筛选条件", db.Filters)}
   ${group("数据库读取列", db.Columns)}
   ${group("接口返回字段", db.Returns)}
   ${group("调用路径", db.Path)}
   ${group(
     "源码依据",
     db.Evidence?.map((v) => v.Name + " · " + v.Path + ":" + v.Line),
   )}
   </div>`;
}
layer.addEventListener("change", (event) => {
  if (!event.target.matches("[data-shard-mode]")) return;
  const panel = event.target.closest(".shardLookup");
  panel.querySelector("[data-config-env]").hidden = event.target.value !== "config";
  panel.querySelector("[data-shard]").textContent = event.target.value === "config" ? "查看配置" : "解析分表";
  panel.querySelector("[data-auto-env]").hidden = event.target.value !== "auto";
  panel.querySelector("[data-direct-profile]").hidden = event.target.value !== "direct";
  panel.querySelector("output").textContent = "";
});
async function resolveShard(button, entry, updateLocal) {
  const panel = button.closest(".shardLookup");
  const result = panel.querySelector("output");
  const shardValues = panel.querySelector("input").value.trim().replaceAll("，", ",");
  const mode = panel.querySelector("select").value;
  const checkApollo = ["auto", "config", "apollo", "combined", "direct"].includes(mode);
  const env = panel.querySelector(mode === "config" ? "[data-config-env] input" : "[data-auto-env] input").value.trim();
  if (["auto", "config"].includes(mode) && env && !/^[a-zA-Z0-9_-]{1,64}$/.test(env)) {
    result.textContent = "环境名仅限字母、数字、下划线和连字符。";
    return;
  }
  const profile = mode === "direct" ? panel.querySelector("[data-direct-profile] input").value.trim() : "default";
  if (checkApollo && !/^[a-zA-Z0-9_-]{1,64}$/.test(profile)) {
    result.textContent = "请输入本机配置名，仅限字母、数字、下划线和连字符。";
    return;
  }
  if ((!checkApollo || shardValues) && !/^\d{1,19}(?:\s*,\s*\d{1,19}){0,99}$/.test(shardValues)) {
    result.textContent = "请输入 1–100 个数字串，每个不超过 19 位。";
    return;
  }
  let shardProfile = checkApollo ? profile : "";
  if (mode === "direct") shardProfile = "direct:" + profile;
  if (mode === "config") shardProfile = "config:" + env;
  if (mode === "auto") shardProfile = env ? "auto:" + env : "auto";
  const controls = panel.querySelectorAll("button, select, input");
  controls.forEach(el => { el.disabled = true; });
  result.textContent = "";
  try {
    const shardConfig = mode === "file" || mode === "combined" ? await invoke("pick_config") : "";
    if (shardConfig == null || !panel.isConnected) return;
    result.textContent = "正在核对分表规则与查询条件…";
    const data = JSON.parse(await invoke(entry.method ? "trace_api" : "trace_calls", {
      ...entry, fetchDeps: false, httpConfig: routeFile, shardValues, shardConfig,
      shardProfile,
    }));
    if (panel.querySelector("select").value !== mode) return;
    const access = [...(data.ServiceFlow?.Nodes || []).flatMap(n => n.Accesses || []),
      ...(data.Flow?.Nodes || [])].find(n => n.Database?.ShardSource === panel.dataset.source &&
        JSON.stringify(n.Database.Path) === panel.dataset.path);
    if (!access) throw new Error("链路已变化，请刷新索引后重试。");
    const db = access.Database;
    const notes = db.ShardDiagnostics || [];
    if (mode === "config") {
      updateLocal(data, env);
      return;
    }
    const start = notes.length ? db.Rules.indexOf(notes[0]) : db.Rules.findIndex(r => r.startsWith("源码依据 ·")) + 1;
    result.textContent = [...db.Rules.slice(Math.max(0, start)),
      ...db.Filters, db.Order, db.Pagination].filter(Boolean).join("\n");
  } catch (error) {
    result.textContent = String(error);
  } finally {
    controls.forEach(el => { el.disabled = false; });
  }
}
function render(g, entry, restore) {
  const addresses = g.HTTPAddresses || [];
  const httpNodes = g.ServiceFlow?.Nodes.filter((n) => n.HTTP) || [];
  const observed = httpNodes.filter((n) => (n.Hits ?? n.HTTP?.Route?.Hits) > 0).length;
  const missing = g.MissingModules || [],
    downloads = g.Downloads || [];
  const failed = downloads.filter((d) => d.Error);
  const status = downloads
    .map((d) => d.Module + " · " + (d.Error || "已下载"))
    .join("\n");
  const fetchButton = `${downloads.length ? `<small title="${esc(status)}">已下载 ${downloads.length - failed.length}${failed.length ? " · 失败 " + failed.length : ""}</small>` : ""}${missing.length ? `<button data-fetch title="${esc("使用本机 Go 配置联网下载到模块缓存并重算，可能继续下载间接依赖。\n" + missing.join("\n") + "\n" + status)}">${failed.length ? "重试下载" : "下载缺失依赖"} · ${missing.length}</button>` : ""}`;
  const nodes = g.Nodes,
    edges = g.Edges || [],
    rpc = edges.filter((e) => e.Kind === "grpc");
  const parents = new Map();
  for (const e of edges)
    if (!parents.has(e.To) && e.To !== 0) parents.set(e.To, e);
  const repo = (n) => {
    const r = g.Repositories[n.Repo];
    if (r.Cached) return "Go 缓存 · " + r.Modules[0].Name.split("/").at(-1);
    return r.Path === "." ? g.Roots[n.Root] : r.Path;
  };
  const where = (n) => esc(g.Roots[n.Root] + "/" + n.Path + ":" + n.Line);
  // Expand each function only at its first BFS parent. All other incoming
  // edges stay visible as references, including recursion and shared helpers.
  const children = nodes.map(() => []);
  edges.forEach((e, i) => children[e.From].push(i));
  const gapsByNode = nodes.map(() => []);
  for (const gap of g.Gaps || []) gapsByNode[gap.From].push(gap);
  let view = g.Flow ? "flow" : "logic";
  let overview = true;
  const services = new Set(
    (g.ServiceFlow?.Nodes || g.Flow?.Nodes || [])
      .map((n) => n.ServiceLane)
      .filter(Boolean),
  );
  let flow =
      g.ServiceFlow &&
      (services.size > 2 ||
        g.ServiceFlow.Nodes.some((n) => n.HTTP) ||
        g.ServiceFlow.Nodes.some((n) => n.Kind === "并发"))
        ? g.ServiceFlow
        : g.StageFlow
          ? stageView(g)
          : g.CoreFlow || g.Flow,
    selectedStep = 1;
  if (restore) {
    flow = restore.stage ? stageView(g, restore.open) : g[restore.view] || flow;
    selectedStep = flow.Nodes[restore.id - 1] ? restore.id : flow.Entry;
  }
  function showFlow(target, id) {
    flow = target;
    selectedStep = id;
    draw();
  }
  function logicPanel(idx) {
    const ids = overview
      ? [
          ...new Set([
            ...g.Overview,
            ...(g.Flow?.Nodes || [])
              .filter((n) => n.Resource || n.Database)
              .map((n) => n.Function),
          ]),
        ]
      : [idx];
    if (!overview)
      for (const i of children[idx]) {
        const e = edges[i];
        if (g.Logic[e.To].Decisions && !ids.includes(e.To)) ids.push(e.To);
      }
    ids.sort(
      (a, b) => Number(!!g.Logic[b].Decisions) - Number(!!g.Logic[a].Decisions),
    );
    const desc = g.API?.Description?.split("\n")[0];
    const counts = ids.flatMap((id) =>
      (g.Logic[id].Steps || []).flatMap((s, i, steps) => {
        if (s.Kind !== "统计" || i === 0) return [];
        const guard = steps[i - 1];
        if (guard.Kind !== "如果" || guard.Depth !== 0 || s.Depth !== 1)
          return [];
        return [
          `<button class="rule count" data-proof="${id}" data-line="${s.Line}" data-end="${s.EndLine || s.Line}" style="--level:0"><span>统计</span><div>当 ${esc(guard.Text)} 成立时，${esc(s.Text)}</div><code>L${s.Line}</code></button>`,
        ];
      }),
    );
    q("#steps").innerHTML = `<div class="logicPanel">
      <div class="logicIntro"><b>${esc(overview ? desc || g.API?.Path || nodes[0].Name : nodes[idx].Name)}</b>
      <small>${overview ? "按源码整理的关键步骤 · 点击行号核对实现" : "当前函数 · 缩进表示进入分支"}</small>
      ${!overview ? "<button data-summary>← 接口逻辑总览</button>" : ""}</div>
      ${counts.length ? `<div class="ruleCard">${counts.join("")}</div>` : ""}
      ${ids
        .map((id) => {
          const impl = g.Logic[id],
            n = nodes[id];
          if (impl.Decisions && (overview || id !== idx)) {
            const title = n.Name.split(".").at(-1);
            return `<div class="ruleCard"><div class="ruleHead"><b>${esc(impl.Purpose || title)} · 判定顺序</b><small>按顺序判断，命中即返回 · ${esc(repo(n))}</small></div>
      ${impl.Decisions.map((r, k) => `<button class="conditionRow" data-proof="${id}" data-line="${r.Line}" data-end="${r.EndLine || r.Line}"><span>${k + 1}</span><div>${esc(r.Kind)}</div><b>返回 ${esc(r.Text)}</b><code>L${r.Line}</code></button>`).join("")}</div>`;
          }
          const steps = impl.Steps || [];
          const visible = steps.filter((s) => s.Kind !== "日志");
          const rows = [];
          for (let i = 0; i < visible.length; i++) {
            const s = visible[i],
              next = visible[i + 1];
            let answer = "";
            if (
              s.Kind === "如果" &&
              next?.Depth === s.Depth + 1 &&
              next.Kind.endsWith("返回")
            ) {
              answer = next.Text;
              i++;
            }
            const kind = s.Kind.endsWith("返回")
              ? "result"
              : s.Kind === "如果"
                ? "check"
                : s.Kind === "统计" || s.Kind === "循环"
                  ? "count"
                  : "";
            rows.push(
              `<button data-proof="${id}" data-line="${s.Line}" data-end="${answer ? next.EndLine || next.Line : s.EndLine || s.Line}" class="rule ${kind}" style="--level:${s.Depth}"><span>${esc(s.Kind)}</span><div>${esc(s.Text)}${answer ? `<b>返回 ${esc(answer)}</b>` : ""}</div><code>L${s.Line}</code></button>`,
            );
          }
          return `<div class="ruleCard"><div class="ruleHead"><b>${esc(impl.Purpose || n.Name)}</b><small>${esc(repo(n))} · ${esc(n.Path.split("/").at(-1))} · L${n.Line}</small></div>
        ${rows.join("") || "<small>没有可整理的非日志语句</small>"}
        ${steps.length > visible.length ? `<small>略去 ${steps.length - visible.length} 条日志，源码中可查看</small>` : ""}</div>`;
        })
        .join("")}</div>`;
    q("#steps").scrollTop = 0;
  }

  function branch(i = -1) {
    const e = edges[i],
      id = e?.To ?? 0,
      n = nodes[id];
    const ref = e && parents.get(id) !== e;
    const calls = children[id];
    const gaps = gapsByNode[id];
    const external = gaps.filter((x) => x.Reason.startsWith("工作区外"));
    const label = e
      ? (e.RPC ? "gRPC" : e.Kind === "interface" ? "接口" : "Go") +
        " · L" +
        e.Line
      : "入口";
    const row = `<button data-branch="${i}" class="treeRow"><b>${esc(e?.RPC || n.Name)}</b>
    <small>${label} · ${esc(repo(n))}${e?.Candidate ? ' · <em class="orange">候选</em>' : ""}${ref ? " · ↗ 引用" : ""}${gaps.length ? " · 未解析 " + gaps.length : ""}</small></button>`;
    if (ref) return row;
    const outside = external
      .map(
        (x) =>
          `<div class="boundary">L${x.Line} · ${esc(x.Name)}<small>${esc(x.Reason)}</small></div>`,
      )
      .join("");
    if (!calls.length && !outside) return row;
    // Put calls in the caller's repository first without discarding support code.
    const local = (j) => Number(nodes[edges[j].To].Repo === n.Repo);
    const ordered = [...calls].sort((a, b) => local(b) - local(a));
    return `<div class="treeGroup"><div class="treeHead"><button data-fold aria-expanded="true" aria-label="展开或折叠分支">⌄</button>${row}</div><div class="twigs">${ordered.map(branch).join("")}${outside}</div></div>`;
  }
  const start = g.API
    ? `<div class="httpStart"><b>${esc(g.API.Method)} ${esc(g.API.Path)}</b><small>注册 · ${where(g.API.Registration)}</small></div><div class="connector">↓ HTTP Handler</div>`
    : "";
  function showTree(scroll) {
    const steps = q("#steps");
    if (!steps.querySelector(".treeRow")) steps.innerHTML = start + branch();
    steps.querySelector(".selected")?.classList.remove("selected");
    const item = steps.querySelector(
      `[data-branch="${edges.indexOf(trail[active - 1])}"]`,
    );
    item.classList.add("selected");
    if (scroll) {
      for (let p = item.parentElement; p !== steps; p = p.parentElement) {
        if (p.hidden) {
          p.hidden = false;
          p.previousElementSibling
            .querySelector("[data-fold]")
            .setAttribute("aria-expanded", "true");
        }
      }
      item.scrollIntoView({ block: "nearest" });
    }
  }

  let trail = [],
    active = 0,
    all = !rpc.length;
  layer.innerHTML = `<header><strong>调用链</strong><b>${esc(g.API ? g.API.Method + " " + g.API.Path : nodes[0].Name)}</b><small>${services.size ? services.size + " 个服务 · " : ""}${nodes.length} 个函数 · ${rpc.length} 条 gRPC 连线${httpNodes.length ? " · HTTP " + httpNodes.length + (observed ? " · 网关已观测 " + observed : " 条候选") : ""}${g.Truncated ? " · 已截断" : ""}</small>${addresses.length ? `<button popovertarget="http-addresses">HTTP 地址 · ${addresses.length}</button>
 <div id="http-addresses" popover><strong>HTTP 地址 · ${addresses.length}</strong>${addresses.map(a=>`<div><b>${esc(a.Method)}</b><code>${esc(a.Address)}</code>${a.Count>1?`<small>× ${a.Count}</small>`:""}</div>`).join("")}</div>` : ""}${g.API ? "<button data-ai>AI 分析</button>" : ""}${fetchButton}<button data-routes title="${esc(routeFile || "导入本地 JSON 或 YAML 配置与网关快照")}">${routeFile ? "取消部署快照" : "导入路由快照"}</button><button data-close>← 返回${g.API ? "API 详情" : "函数图"}</button></header>
 <div class="traceLayout"><div class="traceMenu"><div class="tabs"><button data-mode="rpc">gRPC · ${rpc.length}</button><button data-mode="all">全部调用</button></div><input placeholder="搜索服务、方法或仓库" aria-label="搜索调用链"><div id="targets"></div></div>
 <div class="tracePath"><div class="panelTitle"><div class="tabs"><button data-view="flow">业务流程</button><button data-view="logic">实现逻辑</button><button data-view="tree">调用树</button><button data-view="path">选中路径</button></div><small title="修改源码后，请在工作区刷新索引">静态推断 · 随索引刷新</small></div><div id="steps"></div></div>
 <div id="evidence"></div></div>`;
  function menu() {
    const term = q("input").value.trim().toLowerCase();
    q('[data-mode="rpc"]').classList.toggle("active", !all);
    q('[data-mode="all"]').classList.toggle("active", all);
    q("#targets").innerHTML =
      (all ? edges : rpc)
        .map((e) => {
          const n = nodes[e.To],
            name = e.RPC || n.Name;
          if (![name, repo(n), n.Path].join(" ").toLowerCase().includes(term))
            return "";
          return `<button data-edge="${edges.indexOf(e)}" class="${trail.at(-1) === e ? "chosen" : ""}"><b>${esc(name)}</b><small>${esc(repo(n))} · L${n.Line}</small>${e.Registration ? `<small>注册 ${where(e.Registration)}</small>` : ""}</button>`;
        })
        .join("") ||
      "<p>没有匹配的调用。可切换到全部调用，或查看未解析项。</p>";
  }
  function goto(e, preserve = false) {
    trail = [];
    if (e) {
      trail.push(e);
      let idx = e.From;
      while (parents.has(idx)) {
        const parent = parents.get(idx);
        trail.unshift(parent);
        idx = parent.From;
      }
    }
    active = trail.length;
    draw(true, preserve);
    menu();
  }
  function draw(bottom, preserve = false) {
    const path = [0, ...trail.map((e) => e.To)];
    for (const el of layer.querySelectorAll("[data-view]"))
      el.classList.toggle("active", el.dataset.view === view);
    q(".traceLayout").classList.toggle("business", view === "flow");
    if (view !== "flow") q("#steps").onclick = null;
    if (view === "flow") {
      if (!preserve) {
        flow.HasServices = !!g.ServiceFlow;
        const init = businessChart(
          q("#steps"),
          flow,
          selectedStep,
          g.Flow.Nodes.length,
          (id, mode) => {
            const current = flow.Nodes[id - 1];
            const match = (target) =>
              target.Nodes.find(
                (n) =>
                  n.Function === current.Function &&
                  n.Line === current.Line &&
                  (!current.RPC || current.RPC === n.RPC),
              )?.ID ||
              target.Nodes.find((n) => current.RPC && n.RPC === current.RPC)
                ?.ID ||
              target.Entry;
            if (mode === "services")
              return showFlow(g.ServiceFlow, match(g.ServiceFlow));
            const source = flow.Overview
              ? match(g.Flow)
              : current.SourceID || current.ID;
            if (mode === "full") return showFlow(g.Flow, source);
            const coreId =
              g.CoreFlow.Nodes.find(
                (n) =>
                  n.SourceID === source ||
                  n.Details?.some((d) => d.ID === source),
              )?.ID || 1;
            if (mode === "core") return showFlow(g.CoreFlow, coreId);
            const sid =
              current.StageID ||
              g.StageFlow.Nodes.find((n) => n.Steps.includes(coreId))?.ID ||
              1;
            const next = stageView(g, mode === "expand" ? sid : 0);
            showFlow(next, next.Nodes.find((n) => n.StageID === sid).ID);
          },
          (item, links, focus, expand) => {
            selectedStep = item.ID;
            if (!item.HTTP) goto(parents.get(item.Function), true);
            else {
              q("#evidence").replaceChildren();
              q("#evidence").scrollTop = 0;
            }
            const panel = q("#evidence");
            panel.insertAdjacentHTML(
              "afterbegin",
              `<div class="flowTitle ${flowHue(item.Kind)}"><span>${item.Steps ? "阶段 " + item.StageID : "步骤 " + (item.CoreID || item.ID)} · ${esc(item.Kind)} · L${item.Line}${item.Candidate ? " · 候选" : ""}</span><b>${esc(item.Text)}</b>${item.ServiceLane ? `<small>${esc(item.ServiceLane)}${item.Callee ? " → " + esc(item.Callee) + " · " + esc(item.RPC || item.Text) : ""}</small>` : ""}
         ${item.Sources?.length ? `<details><summary>已合并 ${item.Sources.length} 处相同路径</summary>${item.Sources.map(loc=>`<p>${where(loc)}</p>`).join("")}</details>` : ""}
         ${item.Registry ? `<small>gRPC 注册名 · ${esc(item.Registry)}</small>` : ""}
         ${item.Deployment ? `<small>版本依据 · ${esc(item.Deployment)}</small>` : ""}
         ${httpEvidence(item.HTTP)}
 ${(item.Accesses || []).map((a) => `<details ${item.HTTP ? "" : "open"}><summary>${esc(a.Text)} · L${a.Line}</summary>${a.Database ? databaseReport(a.Database, !item.HTTP) : resourceReport(a.Resource)}</details>`).join("")}
 ${item.Boundary ? `<small>仅定位到客户端调用，未核实传输协议和下游实现。<br>接收者 · ${esc(item.Boundary.Receiver)}<br>声明依赖 · ${esc(item.Boundary.Module)}</small>` : ""}
 ${item.VersionNote ? `<small>${esc(item.VersionNote)}</small>` : ""}
 ${item.Resource ? resourceReport(item.Resource) : item.Database ? databaseReport(item.Database) : ""}
 ${item.Steps ? `<button data-open-stage>展开阶段 · ${item.Steps.length} 个核心步骤</button>` : ""}
         ${item.Guards?.length ? `<details class="flowDetails" ${expand ? "open" : ""}><summary>前置检查 · ${item.Guards.length}</summary>${item.Guards.map(d => `<p>${esc(d.Text)}<small>${where({...nodes[d.Function], Line:d.Line})}</small></p>`).join("")}</details>` : ""}
         ${item.Details?.length ? `<details class="flowDetails" ${expand ? "open" : ""}><summary>查看细节 · ${item.Details.length} 步</summary><small>点击任一步，在完整流程中定位</small>${item.Details.map((d) => `<button data-detail="${d.ID}"><small>${esc(d.Kind)} · L${d.Line}</small> ${esc(d.Text)}</button>`).join("")}</details>` : ""}
         <small>${item.Kind === "并发" ? "按启动位置查看任务" : links.length ? "接下来" : "当前路径结束"}</small>
         ${links.map((e) => (e.Task ? `<button data-jump="${e.To}">${esc(e.Label)} · ${esc(e.Task)}</button>` : `<button data-jump="${e.To}">${esc([e.Label, e.Outcome, e.Transfer === "call" ? (item.Kind === "HTTP" ? "HTTP 调用" : "gRPC 调用") : e.Transfer === "return" ? "返回 " + flow.Nodes[e.To - 1].ServiceLane : ""].filter(Boolean).join(" · ") || "继续")} → ${esc(flow.Nodes[e.To - 1].Text)}</button>`)).join("")}</div>`,
            );
            const reverse = panel.querySelector("[data-redis-reverse]");
            if (reverse)
              reverse.onclick = () =>
                openCallers(
                  item.Resource.Dynamic
                    ? { redisPrefix: item.Resource.Prefix }
                    : { redisKey: item.Resource.Key },
                );
            for (const btn of panel.querySelectorAll("[data-db-reverse]"))
              btn.onclick = () =>
                openCallers({
                  table: btn.dataset.dbReverse,
                });
            const opener = panel.querySelector("[data-open-stage]");
            if (opener)
              opener.onclick = () => {
                const next = stageView(g, item.StageID);
                showFlow(
                  next,
                  next.Nodes.find((n) => n.StageID === item.StageID).ID,
                );
              };
            for (const button of panel.querySelectorAll("[data-detail]"))
              button.onclick = () => showFlow(g.Flow, +button.dataset.detail);
            for (const button of panel.querySelectorAll("[data-jump]"))
              button.onclick = () => focus(+button.dataset.jump);
            if (item.HTTP) return;
            panel.querySelector("[data-source]").textContent = "查看对应源码";
            const src = panel.querySelector("[data-source]"),
              load = src.onclick;
            const spans = (
              item.Steps
                ? item.Steps.map((id) => g.CoreFlow.Nodes[id - 1])
                : [item]
            )
              .filter((n) => n.Function === item.Function)
              .map((n) => [n.Line, n.EndLine || n.Line]);
            src.onclick = () => highlight(item.Line, load, spans);
          },
        );
        init();
        return;
      }
    } else if (view === "logic") {
      if (!preserve) logicPanel(path[active]);
    } else if (view === "tree") showTree(bottom);
    else {
      q("#steps").innerHTML =
        start +
        path
          .map((idx, k) => {
            const n = nodes[idx],
              e = trail[k - 1];
            const link = e
              ? `<div class="connector ${e.RPC ? "wire" : ""}">↓ L${e.Line} · ${esc(e.RPC ? "gRPC · " + e.RPC : e.Kind === "interface" ? "接口实现" : "Go 调用")}${e.Candidate ? ' <em class="orange">候选</em>' : ""}</div>`
              : "";
            return (
              link +
              `<button class="step ${active === k ? "selected" : ""}" data-step="${k}"><small>${k === 0 ? "入口" : e.RPC ? "服务端实现" : "函数"} · ${esc(repo(n))}</small><b>${esc(n.Name)}</b><small>${where(n)}</small></button>`
            );
          })
          .join("");
      if (bottom) q("#steps").scrollTop = q("#steps").scrollHeight;
    }
    const idx = path[active],
      n = nodes[idx],
      edge = trail[active - 1];
    const proof = (title, loc) =>
      loc
        ? `<h4>${title}</h4><b>${esc(loc.Name)}</b><small>${where(loc)}</small>`
        : "";
    const next = edges.filter((e) => e.From === idx);
    const gaps = gapsByNode[idx];
    q("#evidence").innerHTML =
      `<h3>${esc(n.Name)}</h3><small>${where(n)}</small>${view !== "logic" || overview ? '<button data-logic class="primary">查看实现逻辑</button>' : ""}<button data-source>查看函数源码</button><button data-reverse>按函数反查 API</button><pre hidden></pre>
 ${edge?.RPC ? '<div class="contract"><b>' + esc(edge.RPC) + "</b><button data-rpc>按 gRPC 反查 API</button>" + proof("生成客户端", edge.Client) + proof("服务描述", edge.Descriptor) + proof("服务注册", edge.Registration) + "</div>" : ""}
 ${frameworkReport(idx === 0 ? g.Framework : g.Framework?.filter(d => d.Function === idx))}
 <h4>下游调用 · ${next.length}</h4>
 ${next.map((e) => `<button class="next" data-next="${edges.indexOf(e)}">L${e.Line} → ${esc(e.RPC || nodes[e.To].Name)}${e.Candidate ? "（候选）" : ""}</button>`).join("")}
 ${gaps.length ? "<h4>当前函数未解析 · " + gaps.length + "</h4>" + gaps.map((x) => "<p>L" + x.Line + " " + esc(x.Name) + " · " + esc(x.Reason) + "</p>").join("") : ""}
 <details><summary>全链路未解析 · ${g.Gaps?.length || 0}</summary>${(g.Gaps || []).map((x) => `<button class="next" data-gap="${x.From}">${esc(nodes[x.From].Name)} L${x.Line} · ${esc(x.Name)} · ${esc(x.Reason)}</button>`).join("")}</details>
 ${g.Warnings?.length ? "<details><summary>扫描警告</summary>" + esc(g.Warnings.join("\n")) + "</details>" : ""}`;
    q("#evidence").scrollTop = 0;
    q("[data-reverse]").onclick = () =>
      openCallers({ index: n.Root, path: n.Path, name: n.Name, line: n.Line });
    if (edge?.RPC)
      q("[data-rpc]").onclick = () => openCallers({ rpc: edge.RPC });
    q("[data-source]").onclick = async () => {
      const pre = q("#evidence pre");
      if (!pre.hidden) {
        pre.hidden = true;
        return;
      }
      pre.hidden = false;
      if (g.CacheSource?.[idx]) {
        pre.textContent = g.CacheSource[idx]
          .split("\n")
          .map((s, i) => String(n.Line + i) + "  " + s)
          .join("\n");
        return;
      }
      pre.textContent = "读取中…";
      try {
        const r = JSON.parse(
          await invoke("analyze_file", {
            index: n.Root,
            path: n.Path,
            name: n.Name,
          }),
        );
        const f = r.Files[0],
          fn = f.Functions.find((x) => x.Line === n.Line && x.Name === n.Name);
        if (!fn) throw Error("函数位置已改变，请刷新工作区");
        pre.textContent = f.Source.slice(fn.Line - 1, fn.End)
          .map((s, i) => String(i + fn.Line) + "  " + s)
          .join("\n");
      } catch (e) {
        pre.textContent = String(e);
      }
    };
  }
  function highlight(line, load, spans = [[+line, +line]]) {
    const pre = q("#evidence pre");
    Promise.resolve(load()).then(() => {
      if (!pre.isConnected) return;
      const lines = pre.textContent.split("\n");
      pre.innerHTML = lines
        .map((s) =>
          spans.some(([a, b]) => parseInt(s, 10) >= a && parseInt(s, 10) <= b)
            ? "<mark>" + esc(s) + "</mark>"
            : esc(s),
        )
        .join("\n");
      const mark = pre.querySelector("mark");
      if (mark) pre.scrollTop = mark.offsetTop - pre.clientHeight / 3;
    });
  }
  q("input").oninput = menu;
  layer.onclick = (e) => {
    const b = e.target.closest("button");
    if (!b) return;
    const d = b.dataset;
    if ("close" in d) return close();
    if ("ai" in d) return openAI({method:g.API.Method,url:g.API.Path,repo:g.API.Repo});
    if ("apolloReverse" in d) {
      const [namespace, apollo] = b.closest(".shardLookup").dataset.source.split(" / ");
      return openCallers({ apollo, namespace, env: restore?.env });
    }
    if ("shard" in d) return resolveShard(b, entry, (data, env) => {
      render(data, entry, {
        env, id: selectedStep, stage: !!flow.StageCount, open: flow.Open,
        view: flow === g.ServiceFlow ? "ServiceFlow" : flow === g.Flow ? "Flow" : "CoreFlow",
      });
    });
    if ("routes" in d) {
      const snapshot = entry;
      const select = routeFile ? Promise.resolve("") : invoke("pick_config");
      select.then((file) => {
        if (file == null || !b.isConnected) return;
        routeFile = file;
        traces.clear();
        openTrace(snapshot);
      }).catch((err) => { b.textContent = String(err); });
      return;
    }
    if ("fetch" in d) return openTrace(entry, true);
    if ("summary" in d || "logic" in d) {
      view = "logic";
      overview = "summary" in d;
      if (overview) goto();
      else draw(true);
      return;
    }
    if (d.proof !== undefined) {
      const pos = q("#steps").scrollTop;

      goto(parents.get(+d.proof), true);
      q("#steps").scrollTop = pos;
      highlight(d.line, q("[data-source]").onclick, [
        [+d.line, +(d.end || d.line)],
      ]);
      return;
    }
    if (d.view) {
      if (d.view === "path" && active < trail.length) {
        trail = trail.slice(0, active);
        menu();
      }
      view = d.view;
      overview = active === 0 || (view === "logic" && !!q(".flowPaper"));
      draw(true);
      return;
    }
    if ("fold" in d) {
      const group = b.parentElement.nextElementSibling;
      group.hidden = !group.hidden;
      b.setAttribute("aria-expanded", String(!group.hidden));
      return;
    }
    if (d.branch !== undefined) {
      const edge = edges[d.branch];
      goto(edge);
      return;
    }
    if (d.mode) {
      all = d.mode === "all";
      menu();
    }
    if (d.edge !== undefined) {
      view = "path";
      goto(edges[d.edge]);
    }
    if (d.step !== undefined) {
      active = +d.step;
      draw(false);
    }
    if (d.gap !== undefined) {
      view = "path";
      goto(parents.get(+d.gap));
    }
    if (d.next !== undefined) {
      view = "path";
      const next = edges[d.next];
      trail = trail.slice(0, active);
      trail.push(next);
      active = trail.length;
      draw(true);
      menu();
    }
  };
  draw(false);
  if (restore) {
    for (const panel of layer.querySelectorAll(".shardLookup")) {
      const select = panel.querySelector("[data-shard-mode]");
      select.value = "config";
      select.dispatchEvent(new Event("change", { bubbles: true }));
      panel.querySelector("[data-config-env] input").value = restore.env;
      panel.querySelector("output").textContent = "已更新流程图中的本地配置来源";
    }
  }
  menu();
}
