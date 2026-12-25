import { openCallers } from "./callers.js";
import { openTrace } from "./trace.js";
import { mount, inHub, backToHub, useIndex } from "./workspace.js";
import { isTauri } from "@tauri-apps/api/core";
import { graphlib, layout } from "@dagrejs/dagre";
import {
  createIcons,
  FolderOpen,
  Blocks,
  Minus,
  Plus,
  Scan,
  FileCode2,
  ChevronRight,
  Search,
  ArrowRight,
} from "lucide";
const icons = {
  FolderOpen,
  Blocks,
  Minus,
  Plus,
  Scan,
  FileCode2,
  ChevronRight,
  Search,
  ArrowRight,
};
const refresh = () => createIcons({ icons });
const esc = (s) =>
  String(s)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
const label = {
  if: "条件判断",
  return: "返回",
  assign: "赋值",
  go: "启动协程",
  defer: "注册延迟调用",
  opaque: "折叠语句",
  call: "函数调用",
  exit: "函数结束",
  statement: "语句",
};
const screen = document.createElement("div");
screen.id = "project";
document.body.append(screen);
const q = (s) => screen.querySelector(s);
let report,
  items,
  file,
  fn,
  scale,
  dx,
  dy,
  graph,
  drag,
  busy = false;
export const openLabel = isTauri() ? "打开工作区" : "导入 CLI 报告";
export const viewing = () => screen.childElementCount > 0 || inHub();

export async function openProject() {
  if (busy) return;
  busy = true;
  try {
    if (isTauri()) {
      backToHub();
    } else {
      const picker = document.createElement("input");
      picker.type = "file";
      picker.accept = ".json";
      picker.onchange = async () => {
        try {
          const r = JSON.parse(await picker.files[0].text());
          if (r.Version === 1 && Array.isArray(r.Roots)) {
            useIndex(r);
            screen.replaceChildren();
          } else {
            load(r);
            document.querySelector("#hub").replaceChildren();
          }
        } catch (e) {
          alert("无法打开报告：" + e.message);
        }
      };
      picker.click();
    }
  } catch (e) {
    alert("分析失败：" + e);
  } finally {
    busy = false;
    document.body.classList.remove("loading");
  }
}
function load(r, line, root) {
  if (r.Version !== 1 || !r.Files?.length)
    throw Error("请使用 logicmap analyze -json 生成报告");
  const all = r.Files.flatMap((f) => f.Functions.map((g) => [f, g]));
  if (
    !all.length ||
    all.some(
      ([f, g]) =>
        !Array.isArray(f.Source) ||
        !g.Nodes?.[g.Entry] ||
        !Number.isInteger(g.Entry) ||
        g.Edges?.some(
          (e) =>
            ![e.From, e.To].every((n) => Number.isInteger(n) && g.Nodes[n]),
        ),
    )
  )
    throw Error("报告结构无效");
  report = r;
  items = all;
  screen.innerHTML = `<header><strong><span class="logo"><i data-lucide="blocks"></i></span>LogicMap</strong><b>${esc(r.Project)}</b><small>${r.Files.length} 个文件 · ${items.length} 个函数</small><button id="demo">${line ? "返回工作区" : "返回示例"}</button><button class="primary" id="open"><i data-lucide="folder-open"></i>${openLabel}</button></header>
 <div class="workspace"><aside><div class="filter"><i data-lucide="search"></i><input placeholder="搜索函数或文件" aria-label="搜索函数或文件"></div><div id="functions"></div></aside>
 <main><section></section><div id="canvas"><div id="graph"></div><div class="controls"><button id="out" title="缩小"><i data-lucide="minus"></i></button><button id="actual"></button><button id="in" title="放大"><i data-lucide="plus"></i></button><button id="fit" title="适应画布"><i data-lucide="scan"></i></button></div></div></main>
 <article></article></div>`;
  q("#demo").onclick = () => {
    screen.replaceChildren();
    items = report = fn = file = graph = null;
    if (line) backToHub();
    window.dispatchEvent(new Event("resize"));
  };
  if (line) {
    const trace = q("#open");
    const reverse = document.createElement("button");
    reverse.textContent = "反查 API";
    trace.before(reverse);
    reverse.onclick = () =>
      openCallers({
        index: root,
        path: file.Path,
        name: fn.Name,
        line: fn.Line,
      });
    trace.textContent = "追踪调用链";
    trace.onclick = () =>
      openTrace({ index: root, path: file.Path, name: fn.Name, line: fn.Line });
  } else q("#open").onclick = openProject;
  q("input").oninput = list;
  q("#functions").onclick = (e) => {
    const b = e.target.closest("[data-index]");
    if (b) show(+b.dataset.index);
  };
  q("#in").onclick = () => zoom(1.2);
  q("#out").onclick = () => zoom(1 / 1.2);
  q("#actual").onclick = () => zoom(1 / scale);
  q("#fit").onclick = () => fit(true);
  const canvas = q("#canvas");
  canvas.onwheel = (e) => {
    e.preventDefault();
    if (e.ctrlKey || e.metaKey) zoom(Math.exp(-e.deltaY * 0.01));
    else {
      dx -= e.deltaX;
      dy -= e.deltaY;
      move();
    }
  };
  canvas.onpointerdown = (e) => {
    if (!e.target.closest("button")) {
      drag = [e.clientX - dx, e.clientY - dy];
      canvas.setPointerCapture(e.pointerId);
    }
  };
  canvas.onpointermove = (e) => {
    if (drag) {
      dx = e.clientX - drag[0];
      dy = e.clientY - drag[1];
      move();
    }
  };
  canvas.onlostpointercapture = () => (drag = null);
  screen.onclick = (e) => {
    const b = e.target.closest("[data-node]");
    if (b) select(+b.dataset.node, !b.classList.contains("box"));
  };
  list();
  show(
    Math.max(
      0,
      items.findIndex(([, g]) => g.Line === line),
    ),
  );
}
function list() {
  const term = q("input").value.toLowerCase();
  q("#functions").innerHTML =
    items
      .map(([f, g], i) =>
        (f.Path + " " + g.Name).toLowerCase().includes(term)
          ? `<button data-index="${i}" class="${fn === g ? "chosen" : ""}"><b>${esc(g.Name)}</b><small>${esc(f.Path)}:${Number(g.Line)}</small></button>`
          : "",
      )
      .join("") || "<p>没有匹配的函数</p>";
}
function show(index) {
  [file, fn] = items[index];
  q("#functions .chosen")?.classList.remove("chosen");
  q('[data-index="' + index + '"]')?.classList.add("chosen");
  const warnings = report.Warnings || [];
  q("section").innerHTML =
    `<div><h2>${esc(fn.Name)}</h2><div class="route"><em>Go</em>${esc(file.Path)} · L${Number(fn.Line)}–${Number(fn.End)}</div></div><small>${fn.Nodes.length} 节点${warnings.length ? " · " + warnings.length + " 个文件解析失败" : ""}</small>`;
  q("section").title = warnings.join("\n");
  graph = new graphlib.Graph({ multigraph: true })
    .setGraph({ nodesep: 35, ranksep: 48, marginx: 26, marginy: 26 })
    .setDefaultEdgeLabel(() => ({}));
  fn.Nodes.forEach((n, i) =>
    graph.setNode(String(i), { width: 222, height: 62 }),
  );
  (fn.Edges || []).forEach((e, i) =>
    graph.setEdge(
      String(e.From),
      String(e.To),
      { width: e.Label ? 24 : 0, height: e.Label ? 16 : 0, label: e.Label },
      String(i),
    ),
  );
  // Don't run expensive layout on very large functions.
  if (fn.Nodes.length > 350) {
    graph = null;
    q("#graph").innerHTML = "<p>函数超过 350 个节点，请在右侧查看源码。</p>";
    q("#graph").style.transform = "translate(30px,30px)";
    q(".controls").hidden = true;
  } else {
    q(".controls").hidden = false;
    layout(graph);
    const paths = graph
      .edges()
      .map((e) => {
        const a = graph.edge(e);
        return (
          `<polyline points="${a.points.map((p) => p.x + "," + p.y).join(" ")}" stroke="#94a6c3" stroke-width="1.6" fill="none" marker-end="url(#tip)"/>` +
          (a.label
            ? `<text x="${a.x}" y="${a.y + 5}" text-anchor="middle" fill="#516d95">${esc(a.label)}</text>`
            : "")
        );
      })
      .join("");
    q("#graph").innerHTML =
      `<svg style="position:absolute;overflow:visible"><defs><marker id="tip" markerWidth="7" markerHeight="7" refX="6" refY="3" orient="auto"><path d="M0 0L6 3L0 6Z" fill="#94a6c3"/></marker></defs>${paths}</svg>` +
      fn.Nodes.map((n, i) => {
        const p = graph.node(String(i));
        return `<button class="node box" style="left:${p.x}px;top:${p.y}px" data-node="${i}"><small class="${n.Kind === "if" || n.Kind === "opaque" ? "orange" : n.Kind === "return" || n.Kind === "exit" ? "green" : "blue"}">${i === fn.Entry ? "入口 · " : ""}${esc(label[n.Kind])} · L${Number(n.Line)}</small><b>${esc(n.Text)}</b></button>`;
      }).join("");
    fit(false);
  }
  select(fn.Entry, false);
  refresh();
}
function select(i, center) {
  const n = fn.Nodes[i];
  q(".selected")?.classList.remove("selected");
  q('.box[data-node="' + i + '"]')?.classList.add("selected");
  if (center && graph) {
    const p = graph.node(String(i));
    dx = q("#canvas").clientWidth / 2 - p.x * scale;
    dy = q("#canvas").clientHeight * 0.4 - p.y * scale;
    move();
  }
  const links = (fn.Edges || []).filter((e) => e.From === i);
  const source = file.Source.slice(fn.Line - 1, fn.End)
    .map((line, k) => {
      const num = fn.Line + k,
        id = fn.Nodes.findIndex((a) => a.Line === num);
      return `<div class="line ${num >= n.Line && num <= n.End ? "hl" : ""}" ${id >= 0 ? 'data-node="' + id + '"' : ""}><u>${Number(num)}</u>${esc(line)}</div>`;
    })
    .join("");
  q("article").innerHTML =
    `<div class="panelTitle">节点详情 · ${esc(label[n.Kind])}</div><div class="inner"><pre>${esc(n.Text)}</pre>
 ${n.Kind === "opaque" ? "<p>此语句已折叠，连线只表示源码顺序，内部跳转未分析。</p>" : ""}
 ${links.length ? "<h4>后续节点</h4>" : ""}${links.map((e) => `<button class="next" data-node="${e.To}"><em>${esc(e.Label || "→")}</em><span>${esc(fn.Nodes[e.To].Text)}</span></button>`).join("")}
 <h4>函数源码 · L${Number(n.Line)}</h4><div class="snippet">${source}</div><p>Go AST · 函数内静态分析</p></div>`;
  const box = q(".snippet");
  const hl = q(".hl");
  if (hl) box.scrollTop = hl.offsetTop - box.clientHeight / 3;
}
function fit(all) {
  if (!graph) return;
  const c = q("#canvas"),
    g = graph.graph();
  scale = Math.min(
    1,
    c.clientWidth / g.width,
    all ? (c.clientHeight - 65) / g.height : 1,
  );
  if (!all) scale = Math.max(0.72, scale);
  dx = (c.clientWidth - g.width * scale) / 2;
  dy = 10;
  if (!all && g.width * scale > c.clientWidth)
    dx = c.clientWidth / 2 - graph.node(String(fn.Entry)).x * scale;
  move();
}
function zoom(k) {
  const c = q("#canvas"),
    z = Math.max(0.08, Math.min(2, scale * k));
  dx = c.clientWidth / 2 + ((dx - c.clientWidth / 2) * z) / scale;
  dy = c.clientHeight / 2 + ((dy - c.clientHeight / 2) * z) / scale;
  scale = z;
  move();
}
function move() {
  q("#graph").style.transform =
    "translate(" + dx + "px," + dy + "px) scale(" + scale + ")";
  q("#actual").textContent = Math.round(scale * 100) + "%";
}

mount(load, openProject);
