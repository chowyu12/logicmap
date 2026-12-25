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
  tab = "functions",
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
  tab = "functions";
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
 ${ws && desktop ? button("refresh", icon("refresh-cw"), "", "刷新索引") : ""}
 ${button(desktop ? (ws ? "add" : "open") : "import", icon(ws ? "folder-plus" : "folder-open") + (desktop ? (ws ? "添加目录" : "打开目录") : "导入报告"), "primary")}</header>`;
  if (!ws) {
    page.insertAdjacentHTML(
      "beforeend",
      `<div class="landing"><div><span class="hero">${icon("folder-tree")}</span>
 <h1>从本地源码创建工作区</h1>
 <p>选择一个父目录，或同时选择多个仓库。<br>LogicMap 会识别 Git 仓库和 Go 模块，建立可搜索的函数索引。</p>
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
   [ws.Files?.length || 0, "Go 文件", "file-code-2"],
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
            `<div><b>${esc(r.name)}</b><small>${esc(r.Path === "." ? ws.Roots[r.Root] : r.Path)}</small></div><small>${fmt(r.count)}</small>`,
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
    `<div><h2>${esc(r?.name || "整个工作区")}</h2><small title="${esc(r?.location || "")}">${esc(r?.location || paths.length + " 个根目录 · " + repos.filter((x) => !x.Git).length + " 组普通目录源码")}</small></div><div class="tabs">${button("functions", icon("braces") + "函数", tab === "functions" ? "active" : "")}${button("links", icon("network") + "仓库依赖", tab === "links" ? "active" : "")}${button("modules", icon("box") + "模块", tab === "modules" ? "active" : "")}</div>`;
  q(".tools").innerHTML =
    `<div class="query">${icon("search")}<input aria-label="搜索工作区" placeholder="${tab === "functions" ? "搜索函数、包名或文件路径" : tab === "links" ? "搜索仓库或 import 路径" : "搜索模块路径"}" value="${esc(term)}"></div>` +
    (tab === "functions"
      ? `<label><input type="checkbox" ${generated ? "checked" : ""}>显示生成代码</label>`
      : "");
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
  if (tab === "functions") {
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
      "<p>没有匹配的结果。可切换仓库、清除筛选或检查所选目录。</p>") +
    (count > limit ? button("more", "加载更多", "more") : "");
  list.scrollTop = prev;
  refresh();
}
page.onclick = (e) => {
  const el = e.target.closest("[data-action]");
  if (!el) return;
  const [action, a, b, c] = el.dataset.action.split(":");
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
  if (action === "file") {
    const r = repos[a],
      f = r.files[b],
      s = f.Symbols[c];
    if (!desktop) {
      notify(f.Path + ":" + s.Line + " · 请导入含源码的 analyze 报告");
      return;
    }
    return perform(async () => {
      const json = await invoke("analyze_file", {
        index: r.Root,
        path: f.Path,
        name: s.Name,
      });
      scroll = q(".results").scrollTop;
      const data = JSON.parse(json);
      data.Project = r.name;
      data.Files[0].Path = f.Path;
      showFile(data, s.Line, r.Root);
      page.replaceChildren();
    });
  }
  modulePath = "";
  if (action === "repo" || action === "module") {
    selected = +a;
    if (action === "module") {
      tab = "functions";
      modulePath = repos[selected].Modules[+b].Path;
    }
    library();
  } else tab = action;
  limit = 60;
  term = "";
  scope();
};
