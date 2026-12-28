// Shared by the desktop app and the self-contained CLI export.
// Keep the original path IDs throughout. Never infer reachability by walking
// a merged node: that would invent combinations of unrelated branches.
export function apolloGraph(paths) {
  const key = JSON.stringify;
  const groups = new Map();
  const branches = new Map();
  let depth = 0;
  for (const p of paths) {
    const a = p.Apollo,
      q = a.Query;
    const route = p.Method + " " + p.Path;
    const rpc = p.Edges.map((e) => e.RPC).filter(Boolean);
    depth = Math.max(depth, rpc.length);
    const op = q ? (q.Operation || "SELECT").toUpperCase() : "";
    const kind = !op ? "config" : op === "SELECT" ? "read" : "write";
    const source = [
      a.Namespace,
      a.Key,
      a.Source,
      a.Site.Name,
      a.Site.Path,
      a.Read.replace(/:\d+）/g, "）"),
    ];
    const terminal = key([
      op,
      q?.Instance,
      q?.Tables,
      q?.Filters,
      q?.Writes,
      q?.Order,
      q?.Pagination,
      q?.Columns,
      q?.Returns,
      q?.Engine,
      q?.Count,
      q?.Rules?.map((v) => v.replace(/:\d+）/g, "）")),
      q?.Alternatives,
      q?.FlowLines?.filter((l) => !l.startsWith("读取 · ")),
    ]);
    const branch = key([route, rpc, source]);
    if (!branches.has(branch)) branches.set(branch, new Set());
    branches.get(branch).add(terminal);
    const signature = key([branch, terminal]);
    if (!groups.has(signature))
      groups.set(signature, {
        route,
        rpc,
        source,
        terminal,
        branch,
        kind,
        op,
        a,
        q,
        paths: [],
      });
    groups.get(signature).paths.push(p);
  }
  const rows = [...groups.values()];
  for (const row of rows) {
    // Only share an upstream segment when the set of possible exits agrees.
    row.scope = key([row.source, [...branches.get(row.branch)].sort()]);
    row.order = key([
      row.a.Namespace,
      row.rpc.at(-1),
      String(10000 - row.rpc.length),
      row.route,
      [...row.rpc].reverse(),
      row.kind,
      row.op,
    ]);
  }
  rows.sort((a, b) => a.order.localeCompare(b.order));
  const nodes = new Map(),
    links = new Map();
  for (const [i, row] of rows.entries()) {
    const { route, rpc, a, q, op, kind, scope, terminal } = row;
    let prev;
    function put(col, type, id, title, subtitle, tag) {
      const k = key([col, type, id]);
      if (!nodes.has(k))
        nodes.set(k, {
          col,
          type,
          title,
          subtitle,
          tag,
          rows: [],
          id: nodes.size,
        });
      const n = nodes.get(k);
      n.rows.push(i);
      if (prev) {
        const pair = prev.id + "-" + n.id;
        if (!links.has(pair)) links.set(pair, { from: prev, to: n, rows: [] });
        links.get(pair).rows.push(i);
      }
      prev = n;
    }
    put(0, "api", route, row.paths[0].Path, "", row.paths[0].Method);
    for (let j = 0; j < rpc.length; j++) {
      const pieces = rpc[j].split(".");
      put(
        depth - rpc.length + j + 1,
        "rpc",
        [scope, rpc.slice(j)],
        pieces.pop(),
        pieces.join("."),
        "gRPC",
      );
    }
    put(depth + 1, "config", scope, a.Key, a.Source, a.Namespace);
    if (q) {
      const lock =
        op === "SELECT" && q.Filters?.some((v) => /\bFOR UPDATE\b/i.test(v));
      const filter = (q.Filters || [])
        .map((v) => v.split(" · ")[0])
        .join(" ∧ ");
      put(
        depth + 2,
        kind,
        terminal,
        q.Instance || q.Tables.join("、"),
        [q.Instance ? q.Tables.join("、") : "", filter]
          .filter(Boolean)
          .join(" · "),
        (kind === "write" ? "写入" : lock ? "锁定读" : "读取") + " · " + op,
      );
    }
  }
  const columns = [
    "HTTP 入口",
    ...Array.from({ length: depth }, (_, i) =>
      depth === 1 ? "gRPC 服务" : "gRPC · " + (i + 1),
    ),
    "配置依赖",
  ];
  if (rows.some((r) => r.q)) columns.push("数据库操作");
  return {
    rows,
    nodes: [...nodes.values()],
    links: [...links.values()],
    columns,
  };
}

export function mountApollo(root, report) {
  const all = apolloGraph(report.Matches);
  root.className = "am";
  root.innerHTML = `<div class="am-heading"><div><small>APOLLO　/　配置影响分析</small><h2></h2></div><div class="am-count"></div></div>
  <div class="am-tools"><div class="am-modes"></div><select aria-label="按命名空间筛选"><option value="">全部命名空间</option></select>
  <button data-reset>重置</button><div class="am-space"></div><button data-zoom="-1" aria-label="缩小">−</button><button data-zoom="0">适宽</button><button data-zoom="1" aria-label="放大">＋</button></div>
  <div class="am-note"></div><div class="am-viewport"><div class="am-size"><div class="am-board"></div></div></div>
  <div class="am-info"></div><div class="am-foot"></div>`;
  const find = (s) => root.querySelector(s);
  const add = (parent, tag, cls, text) => {
    const el = document.createElement(tag);
    el.className = cls;
    el.textContent = text;
    parent.append(el);
    return el;
  };
  const viewport = find(".am-viewport"),
    board = find(".am-board"),
    info = find(".am-info"),
    ns = find("select");
  const target = report.Apollo;
  find("h2").textContent = [target.Namespace, target.Key]
    .filter(Boolean)
    .join(" / ");
  find(".am-count").textContent =
    (report.DistinctRoutes || 0) +
    " 条路由　" +
    report.Matches.length +
    " 条原始路径 → " +
    all.rows.length +
    " 条业务路径";
  find(".am-foot").textContent =
    "本地静态分析 · " +
    report.TotalAPIs +
    " 个入口，" +
    report.MissingEntries +
    " 个入口未解析，" +
    report.Gaps +
    " 处调用未解析。配置连线表示使用关系，不代表每次请求都读取配置。";
  for (const name of new Set(all.rows.map((r) => r.a.Namespace)))
    ns.add(new Option(name, name));
  let mode = "",
    zoom = 0,
    graph,
    selected = null;
  const where = (n) => report.Roots[n.Root] + "/" + n.Path + ":" + n.Line;
  function evidence(row, open) {
    const outer = add(info, "details", "am-evidence", "");
    outer.open = open;
    const name =
      row.route +
      "　→　" +
      [...row.rpc.map((v) => v.split(".").pop()), row.a.Namespace, row.op]
        .filter(Boolean)
        .join(" → ");
    add(
      outer,
      "summary",
      "",
      name + "　·　" + row.paths.length + " 条原始路径",
    );
    for (const p of row.paths) {
      const a = p.Apollo,
        db = a.Query,
        repo = report.Repositories[p.Repo];
      const d = add(outer, "details", "am-original", "");
      add(
        d,
        "summary",
        "",
        [report.Roots[repo.Root], repo.Path === "." ? "" : repo.Path]
          .filter(Boolean)
          .join("/") +
          (p.Candidate ? "　·　候选" : "") +
          "　·　" +
          p.Edges.length +
          " 次调用",
      );
      d.ontoggle = () => {
        if (!d.open || d.childElementCount > 1) return;
        if (p.Registration)
          add(d, "p", "", "路由注册 · " + where(p.Registration));
        p.Nodes.forEach((n, i) => {
          const line = add(d, "div", "am-hop", n.Name);
          add(line, "small", "", where(n));
          if (i === a.Before) {
            const cfg = add(
              d,
              "div",
              "am-hop config",
              a.Namespace + " / " + a.Key,
            );
            for (const v of [a.Source, a.Read, "使用位置 · " + where(a.Site)])
              add(cfg, "small", "", v);
          }
          const edge = p.Edges[i];
          if (edge?.RPC) {
            const hop = add(
              d,
              "div",
              "am-hop rpc",
              "↓ gRPC · " + edge.RPC + " · L" + edge.Line,
            );
            if (edge.Registration)
              add(hop, "small", "", "注册 · " + where(edge.Registration));
          } else if (edge)
            add(
              line,
              "small",
              "",
              "↓ " +
                (edge.Kind === "interface" ? "接口" : "Go") +
                " · L" +
                edge.Line,
            );
        });
        if (db) {
          const end = add(
            d,
            "div",
            "am-hop " + row.kind,
            row.op +
              " · " +
              [db.Instance, ...db.Tables].filter(Boolean).join(" · "),
          );
          for (const v of db.FlowLines || []) add(end, "small", "", v);
          for (const loc of db.Evidence || [])
            if (["执行查询", "执行 SQL"].includes(loc.Name))
              add(end, "small", "", where(loc));
        }
      };
    }
  }
  function highlight(node) {
    selected = node;
    const match = (obj) => !node || obj.rows.some((i) => node.rows.includes(i));
    for (const obj of [...graph.nodes, ...graph.links]) {
      obj.el.classList.toggle("am-dim", !match(obj));
      obj.el.classList.toggle("am-active", !!node && match(obj));
      if (obj.col != null)
        obj.el.setAttribute("aria-pressed", String(obj === node));
    }
    info.replaceChildren();
    if (!node) return;
    const close = add(info, "button", "am-close", "取消选择 ×");
    close.onclick = () => highlight(null);
    const rows = node.rows.map((i) => graph.rows[i]);
    add(info, "strong", "", node.title + "　·　" + rows.length + " 条业务路径");
    const facts = new Set(rows.flatMap((r) => r.q?.FlowLines || []));
    if (node.type === "config" || node.type === "read" || node.type === "write")
      for (const fact of facts) add(info, "span", "am-fact", fact);
    for (const row of rows) evidence(row, rows.length === 1);
    info.scrollIntoView({ block: "nearest" });
  }
  function fit() {
    const width = board.offsetWidth;
    if (!width || !board.offsetHeight) return;
    const scale =
      zoom || Math.min(1, Math.max(0.66, (viewport.clientWidth - 2) / width));
    board.style.transform = "scale(" + scale + ")";
    Object.assign(find(".am-size").style, {
      width: width * scale + "px",
      height: board.offsetHeight * scale + "px",
    });
    find('[data-zoom="0"]').textContent = zoom
      ? "适宽"
      : Math.round(scale * 100) + "%";
  }
  function draw() {
    selected = null;
    info.replaceChildren();
    board.replaceChildren();
    for (const btn of find(".am-modes").children)
      btn.setAttribute("aria-pressed", String(btn.dataset.mode === mode));
    graph = apolloGraph(
      all.rows
        .filter(
          (r) =>
            (!mode || r.kind === mode) &&
            (!ns.value || r.a.Namespace === ns.value),
        )
        .flatMap((r) => r.paths),
    );
    const { rows, nodes, columns, links } = graph;
    find(".am-note").textContent = rows.length
      ? rows.length +
        " 条业务路径 · " +
        rows.filter((r) => r.paths.some((p) => p.Candidate)).length +
        " 条含候选调用 · 点击节点高亮上下游，展开下方路径查看源码位置。数字表示经过该节点的业务路径数。"
      : "没有匹配的路径";
    if (!rows.length) {
      board.style.height = "0";
      find(".am-size").style.height = "0";
      return;
    }
    const widths = columns.map((_, i) =>
      i === 0
        ? 236
        : i === columns.length - 1
          ? 228
          : i === columns.length - 2
            ? 198
            : 178,
    );
    const left = [];
    let width = 16;
    columns.forEach((label, i) => {
      left.push(width);
      const h = add(board, "div", "am-col", label);
      Object.assign(h.style, { left: width + "px", width: widths[i] + "px" });
      width += widths[i] + 40;
    });
    board.style.width = width - 24 + "px";
    const height = rows.map(() => 84);
    for (const n of nodes) {
      const el = (n.el = add(board, "button", "am-card " + n.type, ""));
      el.style.width = widths[n.col] + "px";
      const tag = add(el, "span", "am-tag", n.tag);
      if (n.rows.length > 1) add(tag, "i", "", n.rows.length);
      add(el, "strong", "", n.title);
      if (n.subtitle) add(el, "small", "", n.subtitle);
      el.onclick = () => highlight(selected === n ? null : n);
      el.setAttribute("aria-pressed", "false");
      const i = n.rows[Math.floor(n.rows.length / 2)];
      height[i] = Math.max(height[i], el.offsetHeight);
    }
    let bottom = 42;
    const y = height.map((h) => {
      bottom += h + 16;
      return bottom - 16 - h / 2;
    });
    board.style.height = bottom + "px";
    // Keep each column collision-free even when branches interleave.
    const last = columns.map(() => 36);
    for (const n of nodes) {
      const h = n.el.offsetHeight;
      const top = Math.max(
        last[n.col] + 6,
        (y[n.rows[0]] + y[n.rows.at(-1)]) / 2 - h / 2,
      );
      n.y = top + h / 2;
      last[n.col] = top + h + 6;
      Object.assign(n.el.style, { left: left[n.col] + "px", top: top + "px" });
    }
    board.style.height = Math.max(bottom, ...last.map((v) => v + 8)) + "px";
    const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    board.prepend(svg);
    for (const link of links) {
      const { from: f, to: t } = link;
      let x = left[f.col] + widths[f.col],
        cy = f.y,
        d = "M" + x + "," + cy;
      function curve(x2, y2) {
        const mid = (x + x2) / 2;
        d += " C" + mid + "," + cy + " " + mid + "," + y2 + " " + x2 + "," + y2;
        x = x2;
        cy = y2;
      }
      for (let col = f.col + 1; col < t.col; col++) {
        curve(left[col], y[link.rows[0]]);
        x += widths[col];
        d += " H" + x;
      }
      curve(left[t.col] - 6, t.y);
      const path = (link.el = document.createElementNS(
        svg.namespaceURI,
        "path",
      ));
      path.setAttribute("d", d + " m0,-3 l5,3 -5,3");
      path.setAttribute("class", t.type);
      svg.append(path);
    }
    fit();
  }
  for (const [id, label] of [
    ["", "全部"],
    ["read", "读取"],
    ["write", "写入"],
    ["config", "仅配置"],
  ]) {
    if (id && !all.rows.some((r) => r.kind === id)) continue;
    const btn = add(find(".am-modes"), "button", "", label);
    btn.dataset.mode = id;
    btn.onclick = () => {
      mode = id;
      draw();
    };
  }
  ns.onchange = draw;
  find("[data-reset]").onclick = () => {
    mode = "";
    ns.value = "";
    zoom = 0;
    draw();
  };
  for (const btn of root.querySelectorAll("[data-zoom]"))
    btn.onclick = () => {
      const step = Number(btn.dataset.zoom);
      zoom = step
        ? Math.max(
            0.5,
            Math.min(
              1.6,
              (zoom || find(".am-size").offsetWidth / board.offsetWidth) +
                step * 0.1,
            ),
          )
        : 0;
      fit();
    };
  board.onclick = (e) => {
    if (!e.target.closest("button")) highlight(null);
  };
  draw();
  const observer = new ResizeObserver(() => {
    if (!root.isConnected) observer.disconnect();
    else fit();
  });
  observer.observe(viewport);
}
