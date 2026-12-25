import { openCallers } from "./callers.js";
import { openTrace, resetTraces } from "./trace.js";
import { invoke, isTauri } from "@tauri-apps/api/core";
import {
  createIcons,
  Blocks,
  FolderOpen,
  FolderPlus,
  FolderTree,
  GitBranch,
  RefreshCw,
  Search,
  ChevronRight,
  ArrowRight,
  FileCode2,
  Network,
  Braces,
  X,
  Layers,
  Box,
} from "lucide";
import "./workspace.css";
const icons = {
  Blocks,
  FolderOpen,
  FolderPlus,
  FolderTree,
  GitBranch,
  RefreshCw,
  Search,
  ChevronRight,
  ArrowRight,
  FileCode2,
  Network,
  Braces,
  X,
  Layers,
  Box,
};
const icon = (n) => `<i data-lucide="${n}"></i>`;
const fmt = (n) => n.toLocaleString("en-US");
const desktop = isTauri();
const page = document.createElement("div");
page.id = "hub";
document.body.append(page);
const q = (s) => page.querySelector(s);
const refresh = () => createIcons({ icons, root: page });
const esc = (s) =>
  String(s)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
const button = (a, html, cls = "", title = "") =>
  `<button data-action="${a}" class="${cls}" title="${esc(title)}">${html}</button>`;
let ws,
  paths = [],
  repos = [],
  selected = -1,
  tab = "apis",
  httpMethod = "",
  filter = "",
  term = "",
  generated = false,
  modulePath = "",
  limit = 60,
  busy = false,
  showFile,
  importReport,
  scroll = 0;
const clear = () => {
  selected = -1;
  tab = "apis";
  httpMethod = "";
  filter = term = modulePath = "";
  limit = 60;
  scroll = 0;
};
export function mount(onFile, onImport) {
  showFile = onFile;
  importReport = onImport;
  if (desktop) render();
}
export function inHub() {
  return page.childElementCount > 0;
}
export function backToHub() {
  render();
  q(".results")?.scrollTo(0, scroll);
}
export function useIndex(r, roots = r.Roots) {
  const groups = (r.Repositories || []).map((repo, id) => {
    const root = roots[repo.Root];
    if (typeof root !== "string") throw Error("无效目录");
    const path = repo.Path === "." ? r.Roots[repo.Root] : repo.Path;
    return {
      ...repo,
      id,
      name: path.split("/").at(-1),
      location: root + (repo.Path === "." ? "" : "/" + repo.Path),
      files: [],
      count: 0,
    };
  });
  for (const f of r.Files || []) {
    const repo = groups[f.Repo];
    repo.files.push(f);
    repo.count += f.Symbols?.length || 0;
  }
  const names = groups.map((g) => g.name);
  for (const group of groups) {
    if (names.indexOf(group.name) !== names.lastIndexOf(group.name)) {
      group.name += " · #" + (group.id + 1);
    }
  }
  for (const group of groups) group.apiCount = 0;
  for (const api of r.APIs || []) groups[api.Repo].apiCount++;
  ws = r;
  paths = roots;
  repos = groups;
  clear();
  render();
}
function notify(message) {
  const el = document.createElement("div");
  el.className = "hubNotice";
  el.textContent = message;
  el.onclick = () => el.remove();
  document.body.append(el);
  setTimeout(() => el.remove(), 6000);
}
async function perform(work) {
  if (busy) return;
  busy = true;
  document.body.classList.add("loading");
  try {
    await work();
  } catch (e) {
    notify(String(e));
  } finally {
    document.body.classList.remove("loading");
    busy = false;
  }
}
export function change(action = "open", index = 0) {
  return perform(async () => {
    const result = await invoke("workspace", { action, index });
    if (!result) return;
    resetTraces();
    const [roots, json] = result;
    if (!json) {
      ws = null;
      paths = [];
      repos = [];
      clear();
      render();
      return;
    }
    const current = repos[selected]?.location;
    useIndex(JSON.parse(json), roots);
    if (current && action !== "open") {
      selected = repos.findIndex((r) => r.location === current);
      render();
    }
  });
}
function render() {
  page.innerHTML = `<header><strong><span class="logo">${icon("blocks")}</span>LogicMap</strong><b class="sep"></b>工作区
 ${button("demo", "订单示例", "demo")}
 ${ws && desktop ? button("callers", "反查 API") : ""}
 ${ws && desktop ? button("refresh", icon("refresh-cw"), "", "刷新索引") : ""}
 ${button(desktop ? (ws ? "add" : "open") : "import", icon(ws ? "folder-plus" : "folder-open") + (desktop ? (ws ? "添加目录" : "打开目录") : "导入报告"), "primary")}</header>`;
  if (!ws) {
    page.insertAdjacentHTML(
      "beforeend",
      `<div class="landing"><div><span class="hero">${icon("folder-tree")}</span>
 <h1>从 HTTP 接口追踪调用链</h1>
 <p>选择一个父目录，或同时选择多个仓库。<br>按路径搜索 API，查看请求和响应，追踪下游 gRPC 实现。</p>
 ${button("open", icon("folder-open") + "选择一个或多个目录", "primary")}
 ${button("demo", "先看订单示例 " + icon("arrow-right"))}
 <small>本机只读分析 · 不执行项目代码</small></div></div>`,
    );
    refresh();
    return;
  }
  const modules = repos.flatMap((r) => r.Modules || []);

  page.insertAdjacentHTML(
    "beforeend",
    `<div class="hubGrid"><div class="library">
 <div class="eyebrow">目录 · ${paths.length}</div>
 ${paths.map((p, i) => `<div class="rootRow" title="${esc(p)}">${icon("folder-open")}<span>${esc(p)}</span>${desktop ? button("remove:" + i, icon("x"), "", "从工作区移除，不删除文件") : ""}</div>`).join("")}
 <div class="repoFilter">${icon("search")}<input aria-label="筛选仓库" placeholder="筛选仓库或模块" value="${esc(filter)}"></div>
 <div id="repositories"></div></div>
 <div class="overview">
 <div class="stats">${[
   [repos.filter((r) => r.Git).length, "Git 仓库", "git-branch"],
   [modules.length, "Go 模块", "box"],
   [ws.APIs?.length || 0, "HTTP 接口", "network"],
   [repos.reduce((a, r) => a + r.count, 0), "函数与方法", "braces"],
 ]
   .map(
     ([v, k, ico]) =>
       `<div>${icon(ico)}<div><strong>${fmt(v)}</strong><small>${k}</small></div></div>`,
   )
   .join("")}</div>
 ${ws.Warnings?.length ? `<details><summary>${ws.Warnings.length} 条扫描警告</summary><pre>${esc(ws.Warnings.join("\n"))}</pre></details>` : ""}
 <div class="scope"></div><div class="tools"></div><div class="results"></div></div></div>`,
  );
  q(".repoFilter input").oninput = (e) => {
    filter = e.target.value;
    library();
  };
  library();
  scope();
}
function library() {
  const needle = filter.toLowerCase();
  q("#repositories").innerHTML =
    button(
      "repo:-1",
      icon("layers") + "整个工作区",
      selected === -1 ? "chosen" : "",
    ) +
    repos
      .filter((r) =>
        [r.location, ...(r.Modules || []).map((m) => m.Name)]
          .join(" ")
          .toLowerCase()
          .includes(needle),
      )
      .map((r) =>
        button(
          "repo:" + r.id,
          icon(r.Git ? "git-branch" : "folder-tree") +
            `<div><b>${esc(r.name)}</b><small>${esc(r.Path === "." ? ws.Roots[r.Root] : r.Path)}</small></div><small>${fmt(tab === "apis" ? r.apiCount : r.count)}</small>`,
          r.id === selected ? "chosen" : "",
          r.location,
        ),
      )
      .join("");
  refresh();
}
function scope() {
  const r = repos[selected];
  q(".scope").innerHTML =
    `<div><h2>${esc(r?.name || "整个工作区")}</h2><small title="${esc(r?.location || "")}">${esc(r?.location || paths.length + " 个根目录 · " + repos.filter((x) => !x.Git).length + " 组普通目录源码")}</small></div><div class="tabs">${button("apis", icon("layers") + "API 目录", tab === "apis" ? "active" : "")}${button("functions", icon("braces") + "函数", tab === "functions" ? "active" : "")}${button("links", icon("network") + "仓库依赖", tab === "links" ? "active" : "")}${button("modules", icon("box") + "模块", tab === "modules" ? "active" : "")}</div>`;
  q(".tools").innerHTML =
    `<div class="query">${icon("search")}<input aria-label="搜索工作区" placeholder="${tab === "apis" ? "搜索 URL、接口描述、分组或 Handler" : tab === "functions" ? "搜索函数、包名或文件路径" : tab === "links" ? "搜索仓库或 import 路径" : "搜索模块路径"}" value="${esc(term)}"></div>` +
    (tab === "functions"
      ? `<label><input type="checkbox" ${generated ? "checked" : ""}>显示生成代码</label>`
      : "");
  if (tab === "apis") {
    const methods = [
      ...new Set((ws.APIs || []).map((api) => api.Method)),
    ].sort();
    q(".tools").insertAdjacentHTML(
      "beforeend",
      `<select aria-label="HTTP 方法"><option value="">全部方法</option>${methods.map((m) => `<option ${m === httpMethod ? "selected" : ""}>${esc(m)}</option>`).join("")}</select>`,
    );
    q("select").onchange = (e) => {
      httpMethod = e.target.value;
      limit = 60;
      results();
    };
  }
  if (modulePath)
    q(".tools").insertAdjacentHTML(
      "beforeend",
      button("functions", "清除模块筛选 " + icon("x"), "", modulePath),
    );
  q(".query input").oninput = (e) => {
    term = e.target.value;
    limit = 60;
    results();
  };
  if (q(".tools label"))
    q(".tools label input").onchange = (e) => {
      generated = e.target.checked;
      limit = 60;
      results();
    };
  results();
}
function results(more = false) {
  const list = q(".results"),
    prev = more ? list.scrollTop : 0;
  const needle = term.trim().toLowerCase();
  const groups = selected < 0 ? repos : [repos[selected]];
  let rows = [],
    count = 0;
  const add = (html) => {
    if (++count <= limit) rows.push(html());
  };
  if (tab === "apis") {
    for (const [i, a] of (ws.APIs || []).entries()) {
      if (
        (selected >= 0 && a.Repo !== selected) ||
        (httpMethod && a.Method !== httpMethod)
      )
        continue;
      if (
        needle &&
        ![
          a.Method,
          a.Path,
          a.Handler,
          a.Description,
          a.Group,
          a.Request,
          a.Response,
          repos[a.Repo].name,
        ]
          .join(" ")
          .toLowerCase()
          .includes(needle)
      )
        continue;
      add(() =>
        button(
          "api:" + i,
          `<em class="verb ${a.Method === "GET" ? "blue" : a.Method === "DELETE" ? "red" : a.Method === "POST" ? "green" : "orange"}">${esc(a.Method)}</em><div><b>${esc(a.Path)}</b><small>${esc(a.Description || a.Handler)}</small></div>${a.Issue ? '<em class="orange">待确认</em>' : ""}<span class="origin">${esc(repos[a.Repo].name)} · ${esc(a.Group)}</span>${icon("chevron-right")}`,
          "match apiRow",
          a.Handler,
        ),
      );
    }
  } else if (tab === "functions") {
    for (const r of groups)
      for (let i = 0; i < r.files.length; i++) {
        const f = r.files[i];
        if (modulePath && f.ModulePath !== modulePath) continue;
        if (!generated && f.Generated) continue;
        const hit =
          !needle ||
          (r.name + " " + f.Path + " " + f.Package)
            .toLowerCase()
            .includes(needle);
        for (let j = 0; j < (f.Symbols?.length || 0); j++) {
          const s = f.Symbols[j];
          if (hit || s.Name.toLowerCase().includes(needle))
            add(() =>
              button(
                "file:" + r.id + ":" + i + ":" + j,
                `<span class="symbol">ƒ</span><div><b>${esc(s.Name)}</b><small>${esc(f.Path)}:${Number(s.Line)}</small></div>${f.Generated ? "<em>生成</em>" : ""}<span class="origin">${esc(r.name)}</span>${icon("chevron-right")}`,
                "match",
                r.location + " · " + f.Path,
              ),
            );
        }
      }
  } else if (tab === "modules") {
    const names = new Map();
    for (const r of repos)
      for (const m of r.Modules || [])
        names.set(m.Name, (names.get(m.Name) || 0) + 1);
    for (const r of groups)
      for (const m of r.Modules || []) {
        if (
          (r.location + " " + m.Name + " " + m.Path)
            .toLowerCase()
            .includes(needle)
        )
          add(() =>
            button(
              "module:" + r.id + ":" + r.Modules.indexOf(m),
              `${icon("box")}<div><b>${esc(m.Name || "未知模块")}</b><small>${esc(paths[r.Root])} · ${esc(m.Path)}/go.mod</small></div>${names.get(m.Name) > 1 ? '<em class="orange">同名 × ' + names.get(m.Name) + "</em>" : ""}${icon("chevron-right")}`,
              "match",
            ),
          );
      }
  } else {
    for (const l of ws.Links || []) {
      if (selected >= 0 && l.From !== selected && l.To !== selected) continue;
      const from = repos[l.From],
        to = repos[l.To];
      if (
        ![from.location, to.location, ...l.Imports]
          .join(" ")
          .toLowerCase()
          .includes(needle)
      )
        continue;
      const link = (r) => button("repo:" + r.id, esc(r.name), "", r.location);
      add(
        () =>
          `<div class="dependency"><div>${link(from)}${icon("arrow-right")}${link(to)}${l.Ambiguous ? '<em class="orange">多个候选</em>' : ""}</div><small>${esc(from.location)} → ${esc(to.location)}</small><details><summary>查看 ${l.Imports.length} 个导入路径</summary><pre>${esc(l.Imports.join("\n"))}</pre></details></div>`,
      );
    }
  }
  list.innerHTML =
    `<div class="eyebrow">${fmt(count)} 条结果${tab === "links" ? " · 根据 Go import 与本地包路径匹配，未验证运行时调用" : tab === "functions" && !desktop ? " · 索引仅含位置，查看源码请导入 analyze 报告" : ""}</div>` +
    (rows.join("") ||
      (tab === "apis"
        ? "<p>没有匹配的 HTTP 接口。请检查目录与筛选条件，或切换到「函数」查看 Go 代码。</p>"
        : "<p>没有匹配的结果。可切换仓库、清除筛选或检查所选目录。</p>")) +
    (count > limit ? button("more", "加载更多", "more") : "");
  list.scrollTop = prev;
  refresh();
}
page.onclick = (e) => {
  const el = e.target.closest("[data-action]");
  if (!el) return;
  const [action, a, b, c] = el.dataset.action.split(":");
  if (action === "callers") return openCallers();
  if (action === "demo") {
    page.replaceChildren();
    return;
  }
  if (action === "import") return importReport();
  if (["open", "add", "refresh", "remove"].includes(action))
    return change(action, +a || 0);
  if (action === "more") {
    limit += 60;
    results(true);
    return;
  }
  if (action === "api") {
    apiDetails(ws.APIs[a]);
    return;
  }
  if (action === "dismiss") {
    q(".apiOverlay")?.remove();
    return;
  }
  if (action === "endpoint") {
    const item = ws.APIs[a];
    return openTrace({ method: item.Method, url: item.Path, repo: item.Repo });
  }
  if (action === "handler") {
    const loc = ws.APIs[a].Entry;
    return openFunction(repos[loc.Repo], loc.Path, loc.Name, loc.Line);
  }
  if (action === "file") {
    const r = repos[a],
      f = r.files[b],
      s = f.Symbols[c];
    if (!desktop) {
      notify(f.Path + ":" + s.Line + " · 请导入含源码的 analyze 报告");
      return;
    }
    return openFunction(r, f.Path, s.Name, s.Line);
  }
  modulePath = "";
  if (action === "repo" || action === "module") {
    selected = +a;
    if (action === "module") {
      tab = "functions";
      modulePath = repos[selected].Modules[+b].Path;
    }
    library();
  } else {
    tab = action;
    library();
  }
  limit = 60;
  term = "";
  scope();
};
function openFunction(r, path, name, line) {
  return perform(async () => {
    const data = JSON.parse(
      await invoke("analyze_file", { index: r.Root, path, name }),
    );
    scroll = q(".results").scrollTop;
    data.Project = r.name;
    data.Files[0].Path = path;
    showFile(data, line, r.Root);
    page.replaceChildren();
  });
}
function apiDetails(a) {
  const i = ws.APIs.indexOf(a);
  const source = (label, loc) =>
    loc
      ? `<div class="apiSource"><small>${label}</small><code>${esc(loc.Path)}:${Number(loc.Line)}</code></div>`
      : "";
  const schema = (title, name, fields) =>
    `<h4>${title} <code>${esc(name || "未声明")}</code></h4>${(fields || []).map((f) => `<div class="apiField"><b>${esc(f.Name)}</b><code>${esc(f.Type)}</code><span>${esc(f.Comment)}</span></div>`).join("")}`;
  const panel = document.createElement("div");
  panel.className = "apiOverlay";
  panel.innerHTML = `<div class="apiDetail" role="dialog" aria-label="API 详情"><div class="panelTitle">API 详情 · ${esc(repos[a.Repo].name)}${button("dismiss", icon("x"), "", "关闭详情")}</div>
 <div class="apiBody"><div class="endpoint"><em class="verb">${esc(a.Method)}</em><b>${esc(a.Path)}</b></div>
 <p>${esc(a.Description || a.Handler)}</p>
 ${a.Issue ? `<p>${esc(a.Issue)}</p>` : desktop ? `<div class="apiActions">${button("endpoint:" + i, icon("network") + "追踪调用链", "primary")}${button("handler:" + i, icon("file-code-2") + "入口函数图")}</div>` : "<p>在桌面应用中打开源码工作区，可追踪下游调用。</p>"}
 <h4>入口与证据</h4><b>${esc(a.Entry?.Name || a.Handler)}</b>
 ${source("接口定义", a.Definition)}${source("路由注册", a.Registration)}${source("入口函数", a.Entry)}
 ${schema("请求", a.Request, a.RequestFields)}${schema("响应", a.Response, a.ResponseFields)}</div></div>`;
  panel.onclick = (e) => {
    if (e.target === panel) panel.remove();
  };
  page.append(panel);
  refresh();
}
window.addEventListener(
  "keydown",
  (e) => {
    if (
      !document.getElementById("callers") &&
      e.key === "Escape" &&
      q(".apiOverlay")
    ) {
      q(".apiOverlay").remove();
      e.stopImmediatePropagation();
    }
  },
  true,
);
