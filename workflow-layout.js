// Keep Dagre's rank order and branch order, then place each rank in service
// lanes. Long jumps travel down the lane gutter instead of crossing cards.
export function workflowLayout(graph, nodes, edges) {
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
  const pitch = Math.max(...nodes.map((n) => pos(n.ID).width)) + 50;
  const ranks = new Map();
  for (const node of nodes) {
    const y = pos(node.ID).y;
    if (!ranks.has(y)) ranks.set(y, []);
    ranks.get(y).push(node);
  }
  let top = 50;
  const rows = [];
  for (const [, rank] of [...ranks].sort(([a], [b]) => a - b)) {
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
      top += height + 46;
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
    const start = a.y + a.height / 2,
      end = b.y - b.height / 2;
    const siblings = e.Transfer === "return" ? returns.get(e.To) : null;
    const offset =
      siblings?.length > 1
        ? 0.5 - siblings.indexOf(e) / (siblings.length - 1)
        : 0;
    const port = b.x + Math.sign(a.x - b.x) * offset * b.width * 0.48;
    const y2 = rows[b.row].top - 24 + offset * 16;
    const long = b.row !== a.row + 1;
    const y1 = long ? rows[a.row].bottom + 22 : y2;
    const points = [
      { x: a.x, y: start },
      { x: a.x, y: y1 },
    ];
    if (long) {
      const x = Math.max(
        8,
        Math.min(
          lanes.length * pitch - 8,
          (a.lane + (a.lane <= b.lane ? 1 : 0)) * pitch + ((i % 3) - 1) * 5,
        ),
      );
      points.push({ x, y: y1 }, { x, y: y2 });
    }
    points.push({ x: port, y: y2 }, { x: port, y: end });
    const label = [
      e.Label,
      e.Transfer === "call"
        ? "gRPC 调用"
        : e.Transfer === "return"
          ? "返回结果"
          : "",
    ]
      .filter(Boolean)
      .join(" · ");
    const w = Math.min(190, label.length * 13 + 16);
    const sx = points[points.length - 3].x;
    const departing =
      long && e.Transfer && Math.abs(points[2].x - a.x) > w + 12;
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
