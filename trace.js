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
function close() {
  generation++;
  layer.replaceChildren();
  layer.onclick = null;
}
window.addEventListener(
  "keydown",
  (e) => {
    if (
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
export async function openTrace(entry) {
  const id = ++generation;
  const fromAPI = !!entry.method;
  layer.innerHTML = `<header><strong>调用链</strong><button>返回${fromAPI ? "API 详情" : "函数图"}</button></header><p>正在本地解析工作区中的函数、客户端和服务注册…</p>`;
  q("button").onclick = close;
  try {
    const graph = JSON.parse(
      await invoke(fromAPI ? "trace_api" : "trace_calls", entry),
    );
    if (id === generation) render(graph);
  } catch (error) {
    if (id === generation) q("p").textContent = String(error);
  }
}
function render(g) {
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
  let tree = true;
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
  layer.innerHTML = `<header><strong>调用链</strong><b>${esc(g.API ? g.API.Method + " " + g.API.Path : nodes[0].Name)}</b><small>${nodes.length} 个函数 · ${rpc.length} 条 gRPC 连线${g.Truncated ? " · 已截断" : ""}</small><button data-close>← 返回${g.API ? "API 详情" : "函数图"}</button></header>
 <div class="traceLayout"><div class="traceMenu"><div class="tabs"><button data-mode="rpc">gRPC · ${rpc.length}</button><button data-mode="all">全部调用</button></div><input placeholder="搜索服务、方法或仓库" aria-label="搜索调用链"><div id="targets"></div></div>
 <div class="tracePath"><div class="panelTitle"><div class="tabs"><button data-view="tree">调用树</button><button data-view="path">选中路径</button></div><small>静态分析 · 候选需核实</small></div><div id="steps"></div></div>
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
  function goto(e) {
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
    draw(true);
    menu();
  }
  function draw(bottom) {
    const path = [0, ...trail.map((e) => e.To)];
    q('[data-view="tree"]').classList.toggle("active", tree);
    q('[data-view="path"]').classList.toggle("active", !tree);
    if (tree) showTree(bottom);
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
      `<h3>${esc(n.Name)}</h3><small>${where(n)}</small><button class="primary" data-source>查看函数源码</button><button data-reverse>按函数反查 API</button><pre hidden></pre>
 ${edge?.RPC ? '<div class="contract"><b>' + esc(edge.RPC) + "</b><button data-rpc>按 gRPC 反查 API</button>" + proof("生成客户端", edge.Client) + proof("服务描述", edge.Descriptor) + proof("服务注册", edge.Registration) + "</div>" : ""}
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
  q("input").oninput = menu;
  layer.onclick = (e) => {
    const b = e.target.closest("button");
    if (!b) return;
    const d = b.dataset;
    if ("close" in d) return close();
    if (d.view) {
      if (d.view === "path" && active < trail.length) {
        trail = trail.slice(0, active);
        menu();
      }
      tree = d.view === "tree";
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
      tree = false;
      goto(edges[d.edge]);
    }
    if (d.step !== undefined) {
      active = +d.step;
      draw(false);
    }
    if (d.gap !== undefined) goto(parents.get(+d.gap));
    if (d.next !== undefined) {
      tree = false;
      const next = edges[d.next];
      trail = trail.slice(0, active);
      trail.push(next);
      active = trail.length;
      draw(true);
      menu();
    }
  };
  draw(false);
  menu();
}
