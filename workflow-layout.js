// Keep the actual method name intact in source links and navigation.
export const serviceLabel = (text) =>
  text.replace(/([a-z0-9])([A-Z])/g, "$1\u200b$2");
export function workflowRanks(nodes, edges, compact = false) {
  // Rank the forward DAG. Keep loopbacks in the drawing.
  const out = nodes.map(() => []),
    state = [],
    order = [],
    rank = nodes.map(() => 0);
  for (const e of edges) out[e.From - 1].push(e.To - 1);
  const visit = (i) => {
    if (state[i]) return;
    state[i] = 1;
    for (const j of nodes[i].Kind === "循环" && compact
      ? [...out[i]].reverse()
      : out[i])
      visit(j);
    order.push(i);
  };
  nodes.forEach((_, i) => visit(i));
  // Keep loop exit paths below the last task, even when the exit is
  // reachable in just one hop. These constraints are never drawn.
  if (compact) {
    const exits = new Map(
      edges
        .filter((e) => nodes[e.From - 1].Kind === "循环" && e.Label === "否")
        .map((e) => [e.From - 1, e.To - 1]),
    );
    const index = new Map(order.map((v, i) => [v, i]));
    for (const e of edges) {
      const target = exits.get(e.To - 1);
      if (
        target !== undefined &&
        index.get(e.From - 1) < index.get(e.To - 1) &&
        index.get(target) < index.get(e.From - 1)
      )
        out[e.From - 1].push(target);
    }
  }
  const done = new Set();
  for (const i of order.reverse()) {
    done.add(i);
    for (const j of out[i])
      if (!done.has(j)) rank[j] = Math.max(rank[j], rank[i] + 1);
  }
  return rank;
}
// Keep Dagre's rank order and branch order, then place each rank in service
// lanes. Long jumps travel down the lane gutter instead of crossing cards.
export function workflowLayout(graph, nodes, edges, compact = false) {
  const groups = new Map();
  function role(n) {
    const name = n.ServiceLane || "入口服务";
    if (!groups.has(name))
      groups.set(name, {
        label: name,
        key:
          groups.size === 0
            ? "entryLane"
            : groups.size % 2
              ? "logic"
              : "resource",
      });
    return groups.get(name);
  }
  nodes.forEach(role);
  const lanes = [...groups.values()];
  const pos = (id) => graph.node(String(id));
  const pitch =
    Math.max(...nodes.map((n) => pos(n.ID).width)) + (compact ? 38 : 50);
  const ranks = new Map();
  for (const node of nodes) {
    const y = pos(node.ID).y;
    if (!ranks.has(y)) ranks.set(y, []);
    ranks.get(y).push(node);
  }
  let top = 50;
  const rows = [];
  const ordered = [...ranks].sort(([a], [b]) => a - b).map(([, rank]) => rank);
  // A burst of calls from the same lane already needs one row per
  // dispatch. Place each receiver beside its own request in that row.
  if (compact) {
    const calls = new Map(
      edges.filter((e) => e.Transfer === "call").map((e) => [e.From, e.To]),
    );
    for (let i = 0; i < ordered.length - 1; i++) {
      const senders = ordered[i],
        receivers = ordered[i + 1];
      if (
        !senders.length ||
        !receivers.length ||
        !senders.every((n) => role(n) === role(senders[0]))
      )
        continue;
      const targets = new Map(receivers.map((n) => [n.ID, n]));
      const pairs = senders.map((n) =>
        [n, targets.get(calls.get(n.ID))].filter(Boolean),
      );
      const paired = pairs.filter((p) => p.length === 2);
      if (!paired.length || paired.some(([a, b]) => role(a) === role(b)))
        continue;
      if (
        (paired.length > 1 &&
          paired.length === senders.length &&
          new Set(receivers.map(role)).size === receivers.length) ||
        receivers.some(
          (n) => n.Kind !== "仅客户端" && !paired.some((pair) => pair[1] === n),
        ) ||
        new Set(paired.map((p) => p[1].ID)).size !== paired.length
      )
        continue;
      const rest = receivers.filter(
        (n) => !paired.some((pair) => pair[1] === n),
      );
      ordered.splice(i, 2, ...pairs, rest);
      i += pairs.length - 1;
    }
  }
  for (const rank of ordered) {
    if (!rank.length) continue;
    const buckets = lanes.map((l) =>
      rank
        .filter((n) => role(n) === l)
        .sort((a, b) => pos(a.ID).x - pos(b.ID).x),
    );
    for (let j = 0; j < Math.max(...buckets.map((b) => b.length)); j++) {
      const height = Math.max(
        ...buckets.map((b) => (b[j] ? pos(b[j].ID).height : 0)),
      );
      buckets.forEach((list, k) => {
        if (!list[j]) return;
        const p = pos(list[j].ID);
        Object.assign(p, {
          row: rows.length,
          lane: k,
          x: (k + 0.5) * pitch,
          y: top + height / 2,
        });
      });
      rows.push({ top, bottom: top + height });
      const decision = compact && buckets.some((list) => list[j]?.Kind === "判断");
      top += height + (decision ? 52 : compact ? 36 : 46);
    }
  }
  // Give alternative returns their own landing ports on a shared response.
  const returns = new Map();
  for (const e of edges)
    if (e.Transfer === "return") {
      if (!returns.has(e.To)) returns.set(e.To, []);
      returns.get(e.To).push(e);
    }
  for (const list of returns.values())
    list.sort((a, b) => pos(a.From).row - pos(b.From).row);
  const paths = edges.map((e, i) => {
    const a = pos(e.From),
      b = pos(e.To);
    if (compact && a.row === b.row && e.Transfer === "call") {
      const dir = Math.sign(b.x - a.x);
      const x1 = a.x + (dir * a.width) / 2,
        x2 = b.x - (dir * b.width) / 2;
      return {
        points: [
          { x: x1, y: a.y },
          { x: x2, y: b.y },
        ],
        x: (x1 + x2) / 2,
        y: a.y,
        width: 44,
        label: Math.abs(x2 - x1) > 80 ? "调用" : "",
        color: "#6542d2",
      };
    }
    const start = a.y + a.height / 2,
      end = b.y - b.height / 2;
    const siblings = e.Transfer === "return" ? returns.get(e.To) : null;
    const offset =
      siblings?.length > 1
        ? 0.5 - siblings.indexOf(e) / (siblings.length - 1)
        : 0;
    const port = b.x + Math.sign(a.x - b.x) * offset * b.width * 0.48;
    const y2 =
      rows[b.row].top - (compact ? 18 : 24) + offset * (compact ? 10 : 16);
    const long = b.row !== a.row + 1;
    const y1 = long || (compact && e.Outcome) ? rows[a.row].bottom + (compact ? 18 : 22) : y2;
    // Two output ports keep the branch results beside their own decision,
    // even when several early returns share the same distant destination.
    const result = compact && e.Outcome;
    const side = e.Label === "是" ? 1 : -1;
    const exitX = result ? a.x + side * pitch * 0.235 : a.x;
    const points = [
      { x: exitX, y: start },
      { x: exitX, y: y1 },
    ];
    if (long) {
      const x = Math.max(
        8,
        Math.min(
          lanes.length * pitch - 8,
          (a.lane + ((result && a.lane === b.lane ? side > 0 : a.lane <= b.lane) ? 1 : 0)) * pitch + ((i % 3) - 1) * 5,
        ),
      );
      points.push({ x, y: y1 }, { x, y: y2 });
    }
    if (result && !long) points.push({ x: exitX, y: y2 });
    points.push({ x: port, y: y2 }, { x: port, y: end });
    if (result) {
      const label = e.Label + " · " + result;
      return {
        points, label, x: exitX, y: y1,
        width: Math.min(pitch / 2 - 10, result.length * (result.length > 6 ? 11 : 12) + 28),
        color: side > 0 ? "#087860" : "#a55514",
      };
    }
    const label = [
      e.Label,
      e.Transfer === "call"
        ? nodes[e.From - 1].Kind === "HTTP"
          ? "HTTP 调用"
          : "gRPC 调用"
        : e.Transfer === "return"
          ? compact
            ? "返回"
            : "返回结果"
          : "",
    ]
      .filter(Boolean)
      .join(" · ");
    const w = Math.min(190, label.length * 13 + 16);
    const sx = points[points.length - 3].x;
    const departing =
      long && (e.Transfer || e.Label === "是" || e.Label === "否") &&
      Math.abs(points[2].x - a.x) > w + 12;
    return {
      points,
      label,
      color:
        e.Transfer === "call"
          ? "#6542d2"
          : e.Transfer === "return"
            ? "#087860"
            : null,
      x: departing
        ? (points[2].x + a.x) / 2
        : port +
          Math.sign(sx - port) * Math.min(Math.abs(sx - port) / 2, w / 2 + 20),
      y: departing ? y1 : y2,
      width: w,
    };
  });
  return { lanes, pitch, width: pitch * lanes.length, height: top, paths };
}
