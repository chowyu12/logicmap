// Shared by the desktop app and the self-contained CLI export.
// Keep the original path IDs throughout. Never infer reachability by walking
// a merged node: that would invent combinations of unrelated branches.
const accessNames = {
  read: "读取",
  write: "写入",
  both: "读写",
  unknown: "读写未确认",
};
function accessKind(items) {
  const read = items.some((a) => a.Read),
    write = items.some((a) => a.Write);
  return read ? (write ? "both" : "read") : write ? "write" : "unknown";
}
export function matchesAccess(kind, mode) {
  return (
    !mode ||
    mode === kind ||
    (kind === "both" && (mode === "read" || mode === "write"))
  );
}
function describes(report) {
  const { Apollo: a, Database: d, Redis: r, Function: f, RPC } = report;
  if (report.TableGroups?.length)
    return [
      "Go 函数 · SQL 反查",
      f.Name,
      "每个表组保留涉及该表的查询。联表可重复归组。条件和候选表随请求变化，模板不代表执行记录。",
    ];
  if (a)
    return [
      "Apollo 配置项",
      [a.Namespace, a.Key].filter(Boolean).join(" / "),
      "配置连线表示使用关系，不代表每次请求都读取配置。",
    ];
  if (d)
    return [
      d.Column ? "数据库字段" : "数据库表",
      [d.Table, d.Column].filter(Boolean).join("."),
      "读写按目标表或字段的实际用途分类，筛选条件中的字段属于读取。",
    ];
  if (r)
    return [
      r.Key ? "Redis Key" : r.Prefix ? "Redis 前缀" : "Redis 配置项",
      r.Key || r.Prefix || r.ConfigKey,
      "过期策略来自调用参数。" + (report.UnknownKeys || 0) + " 处键未确定。",
    ];
  return [
    f ? "Go 函数" : "gRPC 方法",
    f?.Name || RPC,
    "读写依据目标实现及其确定的 Go 调用中识别出的 SQL 和 Redis 操作，不跨下一级 RPC。未确认不代表没有读写。",
  ];
}
// Compare paths within their Go module so two worktrees can share a node,
// without conflating unrelated modules with identical relative filenames.
function sourceFile(loc, report) {
  if (!loc) return "";
  const repo = report.Repositories?.[loc.Repo];
  let result = loc.Path,
    best = -1;
  for (const mod of repo?.Modules || []) {
    const prefix = mod.Path === "." || !mod.Path ? "" : mod.Path + "/";
    if (mod.Name && prefix.length > best && loc.Path.startsWith(prefix)) {
      result = mod.Name + "/" + loc.Path.slice(prefix.length);
      best = prefix.length;
    }
  }
  return result;
}
function operationRow(p, report) {
  if (p.Query) {
    const q = p.Query,
      tables = q.Tables || [],
      site = q.Evidence?.at(-1);
    const op = q.Operation || "SELECT";
    const kind = !tables.length
      ? "unknown"
      : op === "SELECT"
        ? "read"
        : "write";
    const details = q.FlowLines || [];
    const title = p.Nodes.at(-1).Name;
    const source = [title, sourceFile(p.Nodes.at(-1), report)];
    const resource = tables.join(" · ") || "表名未确认";
    const subtitle = [
      q.Branches?.length && q.Branches.length + " 个 SQL 分支",
      q.SQLKind,
      q.Columns?.length && q.Columns.length + " 个查询字段",
      q.Filters?.length && q.Filters.length + " 条筛选描述",
    ]
      .filter(Boolean)
      .join(" · ");
    const terminal = JSON.stringify([
      resource,
      op,
      q.SQL,
      details,
      sourceFile(site, report),
      site?.Line,
    ]);
    return {
      source,
      kind,
      op,
      title,
      resource,
      subtitle,
      terminal,
      details,
      query: q,
    };
  }
  const access = p.Access || p.Redis;
  const unresolved = report.RPC && p.Edges.at(-1)?.To < 0;
  const site = access?.Site;
  const impl = unresolved
    ? null
    : (site &&
        p.Nodes.findLast(
          (n) =>
            n.Root === site.Root && n.Path === site.Path && n.Line <= site.Line,
        )) ||
      p.Nodes.at(-1);
  const source = [impl?.Name, sourceFile(impl, report)];
  const effects = p.Effects || [];
  const kind = accessKind(access ? [access] : effects);
  const op = access?.Operation || accessNames[kind];
  const details = effects.map(
    (e) => accessNames[accessKind([e])] + " · " + e.System + " " + e.Operation,
  );
  const title = impl?.Name || "仅定位到客户端";
  let terminal, resource, subtitle;
  if (access) {
    resource = p.Redis
      ? access.Key || "未知键"
      : [report.Database.Table, report.Database.Column]
          .filter(Boolean)
          .join(".");
    subtitle = p.Redis
      ? [access.Expiry, access.TTL].filter(Boolean).join(" · ")
      : access.Roles.join("、");
    terminal = [
      kind,
      op,
      resource,
      subtitle,
      sourceFile(access.Site, report),
      access.Site.Line,
    ];
  } else {
    terminal = [kind, source, details];
    subtitle = unresolved
      ? "未匹配到服务实现"
      : [...new Set(details)].slice(0, 3).join(" · ") +
        (new Set(details).size > 3 ? " …" : "");
  }
  return {
    source,
    kind,
    op,
    title,
    resource,
    subtitle,
    terminal: JSON.stringify(terminal),
    details,
  };
}

function apolloRow(a) {
  const q = a.Query;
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
  const terminal = JSON.stringify([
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
  return { a, q, source, terminal, kind, op };
}
export function callerGraph(paths, report = {}) {
  const key = JSON.stringify;
  const groups = new Map();
  const branches = new Map();
  let depth = 0;
  for (const p of paths) {
    const item = p.Apollo ? apolloRow(p.Apollo) : operationRow(p, report);
    const { source, terminal } = item;
    const route = p.Method + " " + p.Path;
    const rpc = p.Edges.map((e) => e.RPC).filter(Boolean);
    depth = Math.max(depth, rpc.length);
    const branch = key([route, rpc, source]);
    if (!branches.has(branch)) branches.set(branch, new Set());
    branches.get(branch).add(terminal);
    const signature = key([branch, terminal]);
    if (!groups.has(signature))
      groups.set(signature, {
        route,
        rpc,
        ...item,
        branch,
        paths: [],
      });
    groups.get(signature).paths.push(p);
  }
  const rows = [...groups.values()];
  const scopes = new Map(),
    exits = new Map();
  for (const [branch, targets] of branches) {
    const signature = key([...targets].sort());
    if (!scopes.has(signature)) scopes.set(signature, scopes.size);
    branches.set(branch, scopes.get(signature));
  }
  for (const row of rows) {
    // Only share an upstream segment when the set of possible exits agrees.
    row.scope = key([row.source, branches.get(row.branch)]);
    const chain = key([row.route, row.rpc]);
    if (!exits.has(chain)) exits.set(chain, new Set());
    exits.get(chain).add(row.scope);
    row.chain = chain;
    row.order = key([
      row.a?.Namespace,
      row.rpc.at(-1),
      String(10000 - row.rpc.length),
      row.route,
      [...row.rpc].reverse(),
      row.kind,
      row.op,
    ]);
  }
  // A single RPC can reach multiple access functions. Merge its prefix
  // within that route and only reuse it across routes with identical exits.
  for (const [chain, targets] of exits) {
    const signature = key([...targets].sort());
    if (!scopes.has(signature)) scopes.set(signature, scopes.size);
    exits.set(chain, scopes.get(signature));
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
        [exits.get(row.chain), rpc.slice(j)],
        pieces.pop(),
        pieces.join("."),
        "gRPC",
      );
    }
    if (!a) {
      if (row.resource) {
        put(
          depth + 1,
          "impl",
          scope,
          row.title,
          row.source[1].split("/").slice(-2).join("/"),
          row.query ? "目标函数" : "调用位置",
        );
        put(
          depth + 2,
          kind,
          terminal,
          row.resource,
          row.subtitle,
          accessNames[kind] + " · " + op,
        );
      } else {
        put(
          depth + 1,
          kind,
          scope,
          row.title,
          row.subtitle,
          (report.RPC ? "服务实现" : "目标函数") + " · " + accessNames[kind],
        );
      }
      continue;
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
    rows[0]?.a
      ? "配置依赖"
      : rows[0]?.resource
        ? rows[0]?.query
          ? "目标函数"
          : "访问函数"
        : report.RPC
          ? "服务实现"
          : "目标函数",
  ];
  if (rows[0]?.resource)
    columns.push(report.Redis ? "Redis 操作" : "数据库操作");
  if (rows.some((r) => r.q)) columns.push("数据库操作");
  return {
    rows,
    nodes: [...nodes.values()],
    links: [...links.values()],
    columns,
  };
}

export function mountCallerFlow(root, report, analyzeSQL) {
  const groups = report.TableGroups || [];
  let group = groups[0];
  const loadGraph = () =>
    callerGraph(
      group ? group.Paths.map((i) => report.Matches[i]) : report.Matches,
      report,
    );
  let all = loadGraph();
  root.className = "am";
  root.innerHTML = `<div class="am-heading"><div><small></small><h2></h2></div><div class="am-count"></div></div>
  <div class="am-index" hidden></div><div class="am-tools"><div class="am-modes"></div><select aria-label="按命名空间筛选"><option value="">全部命名空间</option></select>
  <input type="search" aria-label="搜索路径" placeholder="搜索路由、方法或资源"><button data-reset>重置</button><div class="am-space"></div><button data-zoom="-1" aria-label="缩小">−</button><button data-zoom="0">适宽</button><button data-zoom="1" aria-label="放大">＋</button></div>
  <div class="am-note"></div><div class="am-queries"></div><div class="am-viewport"><div class="am-size"><div class="am-board"></div></div></div>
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
  const [label, title, note] = describes(report);
  find(".am-heading small").textContent = label + "　/　反向依赖分析";
  find("h2").textContent = title;
  const search = find(".am-tools input");
  ns.hidden = !report.Apollo;
  find(".am-count").textContent =
    (report.DistinctRoutes || 0) +
    " 条路由　" +
    report.Matches.length +
    " 条原始路径" +
    (group
      ? " · " + groups.length + " 个表组"
      : " → " + all.rows.length + " 条业务路径");
  find(".am-foot").textContent =
    "本地静态分析 · " +
    report.TotalAPIs +
    " 个入口，" +
    report.MissingEntries +
    " 个入口未解析，" +
    report.Gaps +
    " 处调用未解析。" +
    note;
  if (report.Apollo)
    for (const name of new Set(all.rows.map((r) => r.a.Namespace)))
      ns.add(new Option(name, name));
  let mode = "",
    zoom = 0,
    graph,
    selected = null;
  const ids = new Map(report.Matches.map((p, i) => [p, i + 1]));
  function analyzePaths(parent, paths) {
    if (!analyzeSQL || !report.Function || !paths?.length) return;
    const control = add(parent, "div", "am-ai", "");
    const picker = add(control, "select", "", "");
    picker.setAttribute("aria-label", "选择 AI 分析路径");
    for (const p of paths) {
      const last = p.Nodes.at(-2);
      add(picker, "option", "", "#" + ids.get(p) + " · " + p.Path +
        " · " + (last?.Name || "") + " L" + (p.Edges.at(-1)?.Line || ""));
    }
    const button = add(control, "button", "", "AI 解读 SQL");
    button.type = "button";
    button.onclick = () => {
      const p = paths[picker.selectedIndex];
      analyzeSQL(p, ids.get(p));
    };
  }
  function showQuery(parent, q) {
    for (const line of q.FlowLines || [])
      add(parent, "div", "am-query-line", line);
    if (q.SQL) {
      add(parent, "strong", "am-sql-label", q.SQLKind);
      if (!q.Branches?.length) add(parent, "pre", "am-sql", q.SQL);
      else
        q.Branches.forEach((branch, i) => {
          const panel = add(parent, "details", "am-branch", "");
          panel.open = !group || branch.Tables.includes(group.Table);
          add(
            panel,
            "summary",
            "",
            "分支 " +
              (i + 1) +
              " · " +
              (branch.Guard || "候选") +
              " · " +
              branch.Tables.join("、"),
          );
          if (branch.Filters?.length)
            add(
              panel,
              "div",
              "am-query-line",
              "筛选 · " + branch.Filters.join("、"),
            );
          add(panel, "pre", "am-sql", branch.SQL);
        });
    }
  }
  if (group) {
    const box = find(".am-index");
    box.hidden = false;
    const filter = add(box, "input", "am-filter", "");
    filter.type = "search";
    filter.placeholder = "筛选表名或查找 API";
    filter.setAttribute("aria-label", filter.placeholder);
    const list = add(box, "div", "am-groups", "");
    const buttons = groups.map((g) => {
      const b = add(list, "button", "", g.Table);
      add(b, "small", "", g.Routes + " API");
      b.onclick = () => {
        group = g;
        mode = search.value = "";
        all = loadGraph();
        renderModes();
        draw();
      };
      return b;
    });
    filter.oninput = () => {
      const t = filter.value.trim().toLowerCase();
      groups.forEach(
        (g, i) =>
          (buttons[i].hidden = !(
            g.Table.toLowerCase().includes(t) ||
            g.Paths.some((index) =>
              report.Matches[index].Path.toLowerCase().includes(t),
            )
          )),
      );
    };
    search.placeholder = "组内搜索 API、字段或 SQL";
  }
  const where = (n) => report.Roots[n.Root] + "/" + n.Path + ":" + n.Line;
  function evidence(row, open) {
    const outer = add(info, "details", "am-evidence", "");
    outer.open = open;
    const name =
      row.route +
      "　→　" +
      [
        ...row.rpc.map((v) => v.split(".").pop()),
        row.a?.Namespace || row.title,
        row.resource,
        row.op,
      ]
        .filter(Boolean)
        .join(" → ");
    add(
      outer,
      "summary",
      "",
      name + "　·　" + row.paths.length + " 条原始路径",
    );
    if (row.query) showQuery(outer, row.query);
    for (const p of row.paths) {
      const a = p.Apollo,
        db = a?.Query,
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
        if (analyzeSQL && p.Query && report.Function) {
          const number = ids.get(p);
          const button = add(d, "button", "", "AI 解读 SQL · 路径 " + number);
          button.type = "button";
          button.onclick = () => analyzeSQL(p, number);
        }
        if (p.Registration)
          add(d, "p", "", "路由注册 · " + where(p.Registration));
        p.Nodes.forEach((n, i) => {
          const line = add(d, "div", "am-hop", n.Name);
          add(line, "small", "", where(n));
          if (i === a?.Before) {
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
        const access = p.Access || p.Redis;
        if (access) {
          const end = add(
            d,
            "div",
            "am-hop " + row.kind,
            accessNames[row.kind] + " · " + row.op + " · " + row.resource,
          );
          for (const text of [
            row.subtitle,
            access.Evidence,
            where(access.Site),
          ].filter(Boolean))
            add(end, "small", "", text);
          for (const client of access.Clients || [])
            add(
              end,
              "small",
              "",
              "客户端 · " + client.Name + " · " + where(client),
            );
        }
        for (const [i, e] of (p.Effects || []).entries()) {
          const end = add(
            d,
            "div",
            "am-hop " + accessKind([e]),
            row.details[i],
          );
          add(end, "small", "", where(e.Site));
        }
        if (p.Query)
          for (const loc of p.Query.Evidence || [])
            add(d, "div", "am-hop", loc.Name + " · " + where(loc));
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
    const selectedRows = new Set(node?.rows);
    const match = (obj) => !node || obj.rows.some((i) => selectedRows.has(i));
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
    const facts = new Set(
      rows.flatMap((r) => (r.query ? [] : r.q?.FlowLines || r.details || [])),
    );
    if (
      node.type === "config" ||
      node.type === "read" ||
      node.type === "write" ||
      node.type === "both"
    )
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
    const term = search.value.trim().toLowerCase();
    graph =
      !mode && !term && !ns.value
        ? all
        : callerGraph(
            all.rows
              .filter(
                (r) =>
                  (!term ||
                    [
                      r.route,
                      ...r.rpc,
                      r.title,
                      r.resource,
                      r.op,
                      r.subtitle,
                      r.a?.Key,
                      r.query?.SQL,
                      ...(r.details || []),
                    ]
                      .join(" ")
                      .toLowerCase()
                      .includes(term)) &&
                  matchesAccess(r.kind, mode) &&
                  (!ns.value || r.a?.Namespace === ns.value),
              )
              .flatMap((r) => r.paths),
            report,
          );
    const { rows, nodes, columns, links } = graph;
    find(".am-note").textContent = rows.length
      ? rows.length +
        " 条业务路径 · " +
        rows.filter((r) => r.paths.some((p) => p.Candidate)).length +
        " 条含候选调用 · 点击节点高亮上下游，展开下方路径查看源码位置。数字表示经过该节点的业务路径数。"
      : "没有匹配的路径";
    if (group) {
      const index = groups.indexOf(group);
      Array.from(find(".am-groups").children).forEach((b, i) =>
        b.setAttribute("aria-pressed", String(i === index)),
      );
      const queries = find(".am-queries");
      queries.replaceChildren();
      const variants = new Map();
      for (const row of rows) {
        const id = JSON.stringify([row.query.SQL, row.details]);
        if (!variants.has(id))
          variants.set(id, { query: row.query, routes: new Set(), paths: [] });
        variants.get(id).paths.push(...row.paths);
        variants.get(id).routes.add(row.route);
      }
      add(
        queries,
        "strong",
        "",
        group.Table +
          " · " +
          new Set(rows.map((r) => r.route)).size +
          " 个 API",
      );
      if (variants.size) {
        const panel = add(queries, "details", "am-templates", "");
        add(
          panel,
          "summary",
          "",
          "查看 SQL 与筛选条件 · " + variants.size + " 组",
        );
        panel.ontoggle = () => {
          if (!panel.open || panel.childElementCount > 1) return;
          for (const v of variants.values()) {
            const item = add(panel, "details", "", "");
            add(
              item,
              "summary",
              "",
              [...v.routes][0] +
                (v.routes.size > 1 ? " 等 " + v.routes.size + " 个 API" : "") +
                " · " +
                (v.query.SQLKind || "未还原"),
            );
            item.open = variants.size === 1;
            if (v.routes.size > 1)
              add(item, "div", "am-query-line", [...v.routes].join("、"));
            analyzePaths(item, v.paths);
            showQuery(item, v.query);
          }
        };
      }
    }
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
    }
    for (const n of nodes) {
      const i = n.rows[Math.floor(n.rows.length / 2)];
      n.height = n.el.offsetHeight;
      height[i] = Math.max(height[i], n.height);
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
      const h = n.height;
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
  function renderModes() {
    find(".am-modes").replaceChildren();
    for (const [id, label] of [
      ["", "全部"],
      ["read", "读取"],
      ["write", "写入"],
      ["both", "读写"],
      ["unknown", "未确认"],
      ["config", "仅配置"],
    ]) {
      if (id && !all.rows.some((r) => matchesAccess(r.kind, id))) continue;
      const btn = add(find(".am-modes"), "button", "", label);
      btn.dataset.mode = id;
      btn.onclick = () => {
        mode = id;
        draw();
      };
    }
  }
  renderModes();
  search.oninput = draw;
  ns.onchange = draw;
  find("[data-reset]").onclick = () => {
    mode = "";
    if (group) {
      const filter = find(".am-filter");
      filter.value = "";
      filter.oninput();
    }
    search.value = "";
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
