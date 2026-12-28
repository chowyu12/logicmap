import { graphlib, layout } from "@dagrejs/dagre";
import "./business.css";
import {
  workflowLayout,
  workflowRanks,
  serviceLabel,
} from "./workflow-layout.js";

const esc = (s) =>
  String(s)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
function queryFacts(node) {
  const queries = [node, ...(node.Accesses || [])]
    .map((item) => item.Database?.FlowLines)
    .filter((lines) => lines?.length);
  return queries.map((lines) =>
    `<span class="queryFacts">${lines.map((line) => {
      const split = line.indexOf(" · ");
      return split < 0 ? `<span>${esc(line)}</span>` :
        `<span><strong>${esc(line.slice(0, split))}</strong>${esc(line.slice(split + 3))}</span>`;
    }).join("")}</span>`
  ).join("");
}
const hue = (k) =>
  ({
    接收请求: "blue",
    数据库查询: "green",
    数据库写入: "green",
    Redis: "red",
    对象存储: "green",
    HTTP: "purple",
    "HTTP 实现": "green",
    回调: "gold",
    并发: "blue",
    仅客户端: "gold",
    汇合: "green",
    异步: "gold",
    下游处理: "purple",
    查询数据: "purple",
    批量处理: "blue",
    返回结果: "green",
    入口: "blue",
    结束: "green",
    判断: "gold",
    类型判断: "gold",
    通道选择: "gold",
    循环: "gold",
    候选: "gold",
    异常: "red",
    返回: "green",
    gRPC: "purple",
    业务处理: "blue",
    判定规则: "blue",
    统计: "blue",
    待核实: "red",
  })[k] || "slate";

function detailLabel(steps) {
  const labels = [];
  if (steps.some((s) => /校验|解析请求参数|参数无效/.test(s.Text)))
    labels.push("校验");
  if (steps.some((s) => s.Kind === "日志")) labels.push("日志");
  if (steps.some((s) => s.Kind === "异常" || s.Guard || s.Text === "上一步是否出错"))
    labels.push("异常");
  return labels.join("、") || "细节";
}

function dependencyName(n) {
  if (n.Kind === "HTTP" && n.Callee)
    return n.ServiceLane + " → " + n.Callee + " · " + n.Text;
  if (n.Boundary) return n.ServiceLane + " → " + n.Text + "（仅客户端）";
  if (n.RPC)
    return n.Callee
      ? n.ServiceLane + " → " + n.Callee + " · gRPC " + n.RPC.split(".").at(-1) + (n.Registry ? " · " + n.Registry : "")
      : "gRPC · " + n.RPC;
  const r = n.Resource;
  const action = n.Database
    ? [n.Database.Operation || "查询", n.Database.Instance, n.Database.Tables.join(n.Database.Alternatives ? " 或 " : "、")].filter(Boolean).join(" ")
    : [
        r.System === "对象存储" && r.Client ? null : r.System,
        r.Instance || r.Client,
        r.Operation,
      ]
        .filter(Boolean)
        .join(" ");
  return [n.ServiceLane || n.Service, action].filter(Boolean).join(" → ");
}

export function businessChart(host, flow, initial, total, switchFlow, onPick) {
  const { Nodes, Edges, Entry, Partial } = flow;
  const links = Nodes.map(() => []);
  for (const e of Edges || []) links[e.From - 1].push(e);
  const mode = flow.Overview
    ? "services"
    : flow.StageCount
      ? "stage"
      : Nodes[0].SourceID
        ? "core"
        : "full";
  const lanes = Nodes.some((n) => n.ServiceLane) || mode === "stage";
  const resources = Nodes.filter(
    (n) => n.Database || n.Resource || n.RPC || n.Boundary,
  );
  const jumps =
    flow.StageCount || flow.Overview
      ? Nodes
      : Nodes.filter(
          (n) =>
            [
              "入口",
              "数据库查询",
              "业务处理",
              "gRPC",
              "判定规则",
              "统计",
              "结束",
            ].includes(n.Kind) ||
            n.Resource ||
            n.Database,
        );
  host.innerHTML = `<div class="flowTools">
 <div class="flowModes">${[
   ...(flow.HasServices ? [["services", "服务总览"]] : []),
   ["stage", "业务阶段"],
   ["core", "核心步骤"],
   ["full", "完整流程"],
 ]
   .map(
     ([key, name]) =>
       `<button data-mode-flow="${key}" aria-pressed="${mode === key}">${name}</button>`,
   )
   .join("")}</div>
 ${flow.Open ? `<button class="flowSwitch" data-collapse>收起阶段 ${flow.Open}</button>` : ""}
 <select aria-label="定位流程阶段">${jumps.map((n) => `<option value="${n.ID}">${n.ID} · ${esc(n.Kind)}　${esc(n.Text)}</option>`).join("")}</select>
 <button data-zoom="out" title="缩小">−</button><button data-zoom="actual" title="恢复原始大小">100%</button><button data-zoom="in" title="放大">＋</button><button data-zoom="fit">全图</button><button data-zoom="width">适宽</button></div>
 ${resources.length ? `<div class="resourceStrip"><strong>依赖定位</strong>${resources.map((n) => `<button data-resource="${n.ID}" title="${esc(n.RPC || n.Text)}">${n.ID} · ${esc(dependencyName(n))}</button>`).join("")}</div>` : ""}
 <div class="flowPaper"><div class="flowSpace"><div class="flowPlane"></div></div></div>
 <div class="flowInfo">${flow.Overview ? "紫色实线调用 · 绿色虚线返回 · 点击查看路由与版本依据" : flow.StageCount ? `共 ${flow.StageCount} 个业务阶段 · 点击阶段展开` : Nodes[0].SourceID ? `核心 ${Nodes.length} 步 · 已折叠 ${total - Nodes.length} 步` : `完整 ${Nodes.length} 步`} · ${flow.StageCount ? "" : Nodes.filter((n) => n.Kind === "判断").length + " 个判断 · "}${Partial ? esc(flow.Reasons?.length ? "部分流程未解析 · " + flow.Reasons.join("、") : "部分流程未解析，请核实") : "静态推断，点击节点查看上下游"} · 拖动平移</div>`;
  const q = (s) => host.querySelector(s),
    paper = q(".flowPaper"),
    space = q(".flowSpace"),
    plane = q(".flowPlane"),
    select = q("select");
  const graph = new graphlib.Graph({ multigraph: true })
    .setGraph({
      rankdir: "TB",
      ranksep: 39,
      nodesep: 26,
      edgesep: 16,
      marginx: 26,
      marginy: 26,
      ranker: "tight-tree",
    })
    .setDefaultEdgeLabel(() => ({}));
  plane.classList.toggle("serviceOverview", !!flow.Overview);
  plane.classList.toggle("swim", !!lanes);
  plane.innerHTML = Nodes.map(
    (n) =>
      `<button class="bizNode ${hue(n.Kind)} ${n.Steps ? "bizStage" : ""}" data-node="${n.ID}"><span>${n.StageID ? "阶段 " + n.StageID + " · " : ""}${n.Kind === "判断" ? "◇ " : ""}${esc(n.Kind)}${n.RPC && n.Sources?.length ? " · " + n.Sources.length + " 处来源" : ""}${n.HTTP?.Route?.Service ? " · " + esc(n.HTTP.Route.Status) : n.Deployment ? " · 部署版本" : n.VersionNote ? " · 版本候选" : n.Candidate ? " · 候选" : ""}${n.Steps ? "" : `<i>L${n.Line}</i>`}</span><b>${esc(flow.Overview ? serviceLabel(n.Text) : n.Text)}</b>${queryFacts(n)}${n.HTTP ? `<span class="flowBadge">${n.Accesses?.length ? "查看数据库访问 · " + n.Accesses.length + " 项" : "查看实现依据"}</span>` : n.Accesses?.length ? `<span class="flowBadge">${esc([...new Set(n.Accesses.map((a) => (a.Database ? [a.Database.Instance, a.Database.Tables.join(a.Database.Alternatives ? " 或 " : "、")].filter(Boolean).join(" ") : a.Resource.Operation + " " + (a.Resource.Instance || a.Resource.Key || a.Resource.System))))].join("、"))}</span>` : ""}${n.Callee && !flow.Overview ? `<span class="flowBadge">调用 → ${esc(n.Callee)}</span>` : ""}${n.Resource ? `<span class="flowBadge">${esc(n.Resource.Operation)} · 查看访问路径</span>` : n.Database?.Operation ? `<span class="flowBadge">查看写入依据</span>` : n.Database ? `<span class="flowBadge">查看查询 · ${n.Database.Filters?.length || 0} 个筛选条件 · ${n.Database.Columns?.length || 0} 个读取列</span>` : n.Steps ? `<span class="flowBadge">＋ 展开判断与处理 · ${n.Steps.length} 步</span>` : ""}${n.Guards?.length ? `<span class="flowBadge">＋ 前置检查 · ${n.Guards.length}</span>` : ""}${n.Details?.length ? `<span class="flowBadge">＋ 展开${detailLabel(n.Details)} · ${n.Details.length}</span>` : ""}</button>`,
  ).join("");
  const cards = [...plane.children];
  for (const card of cards)
    graph.setNode(card.dataset.node, {
      width: card.offsetWidth,
      height: card.offsetHeight,
    });
  (Edges || []).forEach((e, i) =>
    graph.setEdge(
      String(e.From),
      String(e.To),
      {
        width: e.Label ? Math.min(200, e.Label.length * 13 + 16) : 0,
        height: e.Label ? 20 : 0,
        labelpos: "c",
      },
      String(i),
    ),
  );
  if (flow.Overview) {
    const ranks = workflowRanks(Nodes, Edges || [], true);
    Nodes.forEach((n, i) =>
      Object.assign(graph.node(String(n.ID)), { x: i, y: ranks[i] }),
    );
  } else layout(graph);
  const swim = lanes
    ? workflowLayout(graph, Nodes, Edges || [], flow.Overview)
    : null;
  const { width, height } = swim || graph.graph();
  if (swim)
    plane.insertAdjacentHTML(
      "afterbegin",
      swim.lanes
        .map(
          (l, i) =>
            `<div class="workflowLane ${l.key}" style="left:${i * swim.pitch}px;width:${swim.pitch}px"><strong title="${esc(l.label)}">${esc(l.label)}</strong></div>`,
        )
        .join(""),
    );
  plane.style.width = width + "px";
  plane.style.height = height + "px";
  for (const card of cards) {
    const p = graph.node(card.dataset.node);
    card.style.left = p.x - p.width / 2 + "px";
    card.style.top = p.y - p.height / 2 + "px";
  }
  const paths = graph
    .edges()
    .map((edge) => {
      const {
          points,
          x,
          y,
          width: w,
          label,
          color: transferColor,
        } = swim?.paths[+edge.name] || graph.edge(edge),
        e = Edges[+edge.name];
      const color =
        transferColor ||
        (e.Label === "是"
          ? "#16886e"
          : e.Label === "否"
            ? "#c67737"
            : "#8194b1");
      const caption = label ?? e.Label;
      return `<g data-transfer="${e.Transfer || ""}" data-from="${e.From}" data-to="${e.To}"><polyline points="${points.map((p) => p.x + "," + p.y).join(" ")}" fill="none" stroke="${color}" stroke-width="${e.Transfer ? 2.6 : 1.6}" ${e.Transfer === "return" ? 'stroke-dasharray="6 4"' : ""} stroke-linejoin="round" marker-end="url(#bizArrow${e.Transfer || ""})"/>${caption ? `<rect x="${x - w / 2}" y="${y - 10}" width="${w}" height="20" rx="7" fill="white"/><text x="${x}" y="${y + 4}" fill="${color}" text-anchor="middle" font-size="${e.Outcome?.length > 6 ? 11 : 12}">${esc(caption)}</text>` : ""}</g>`;
    })
    .join("");
  plane.insertAdjacentHTML(
    "afterbegin",
    `<svg class="bizWires" style="width:${width}px;height:${height}px" aria-hidden="true"><defs>${Object.entries(
      { "": "#8194b1", call: "#6542d2", return: "#087860" },
    )
      .map(
        ([id, color]) =>
          `<marker id="bizArrow${id}" markerWidth="7" markerHeight="7" refX="6" refY="3" orient="auto"><path d="M0,0 L6,3 L0,6 Z" fill="${color}"/></marker>`,
      )
      .join("")}</defs>${paths}</svg>`,
  );
  let scale = 1,
    active = Entry;
  function pinLanes() {
    plane.style.setProperty("--lane-top", paper.scrollTop / scale + "px");
  }
  if (flow.Overview) paper.onscroll = pinLanes;
  function zoom(s, center = true) {
    const x =
        (paper.scrollLeft + paper.clientWidth / 2 - space.offsetLeft) / scale,
      y = (paper.scrollTop + paper.clientHeight / 2) / scale;
    scale = Math.min(2, Math.max(0.015, s));
    space.style.width = width * scale + "px";
    space.style.height = height * scale + "px";
    if (flow.Overview) pinLanes();
    plane.style.transform = "scale(" + scale + ")";
    q('[data-zoom="actual"]').textContent = Math.round(scale * 100) + "%";
    if (center) {
      paper.scrollLeft = x * scale + space.offsetLeft - paper.clientWidth / 2;
      paper.scrollTop = y * scale - paper.clientHeight / 2;
    }
  }
  function focus(id, move = true, notify = true, expand = false) {
    active = id;
    const n = Nodes[id - 1],
      p = graph.node(String(id));
    if (move) {
      if (scale < 0.62) zoom(0.88, false);
      paper.scrollLeft = p.x * scale - paper.clientWidth / 2;
      paper.scrollTop = p.y * scale - paper.clientHeight * 0.32;
    }
    for (const c of cards) c.classList.toggle("chosen", c === cards[id - 1]);
    for (const line of plane.querySelectorAll("g"))
      line.classList.toggle(
        "lit",
        +line.dataset.from === id || +line.dataset.to === id,
      );
    for (const button of host.querySelectorAll("[data-resource]"))
      button.classList.toggle("active", +button.dataset.resource === id);
    if (jumps.includes(n)) select.value = String(id);
    if (notify) onPick(n, links[id - 1], focus, expand);
  }
  select.onchange = () => focus(+select.value);
  host.onclick = (e) => {
    const b = e.target.closest("button");
    if (!b) return;
    if (b.dataset.resource) return focus(+b.dataset.resource);
    if (b.dataset.modeFlow) return switchFlow(active, b.dataset.modeFlow);
    if (b.hasAttribute("data-collapse"))
      return switchFlow(Nodes.find((n) => n.StageID === flow.Open).ID, "stage");
    if (b.dataset.node) {
      if (
        Nodes[+b.dataset.node - 1].Steps &&
        !Nodes[+b.dataset.node - 1].Database &&
        !Nodes[+b.dataset.node - 1].Resource
      )
        return switchFlow(+b.dataset.node, "expand");
      focus(+b.dataset.node, scale < 0.62, true, true);
      return;
    }
    switch (b.dataset.zoom) {
      case "in":
        zoom(scale * 1.25);
        break;
      case "out":
        zoom(scale / 1.25);
        break;
      case "actual":
        zoom(1, false);
        focus(active, true, false);
        break;
      case "width":
        zoom(paper.clientWidth / width, false);
        paper.scrollTop = 0;
        break;
      case "fit":
        zoom(
          Math.min(paper.clientWidth / width, paper.clientHeight / height),
          false,
        );
        paper.scrollTop = 0;
        break;
    }
  };
  paper.onpointerdown = (e) => {
    if (e.target.closest("button") || e.button !== 0) return;
    const x = e.clientX + paper.scrollLeft,
      y = e.clientY + paper.scrollTop;
    paper.setPointerCapture(e.pointerId);
    paper.onpointermove = (m) => {
      paper.scrollLeft = x - m.clientX;
      paper.scrollTop = y - m.clientY;
    };
    paper.onlostpointercapture = () => {
      paper.onpointermove = null;
    };
  };
  zoom(
    Math.min(1, Math.max(lanes ? 0.68 : 0.8, (paper.clientWidth - 12) / width)),
    false,
  );
  return () => focus(initial);
}
export { hue as flowHue };
