// Keep Dagre's rank order and branch order, then place each rank in role
// lanes. Long jumps travel down the lane gutter instead of crossing cards.
export function workflowLayout(graph, nodes, edges) {
  const groups = [
    { label: "请求与响应", key: "entryLane" },
    { label: "业务与服务", key: "logic" },
    { label: "数据与外部依赖", key: "resource" },
  ];
  function role(n) {
    if (n.Resource || n.Database) return groups[2];
    if (
      n.Kind === "接收请求" ||
      n.Kind === "入口" ||
      n.Kind === "结束" ||
      n.Kind === "返回结果" ||
      n.Kind === "异常"
    )
      return groups[0];
    return groups[1];
  }
  const lanes = groups.filter((g) => nodes.some((n) => role(n) === g));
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
  const paths = edges.map((e, i) => {
    const a = pos(e.From),
      b = pos(e.To);
    const start = a.y + a.height / 2,
      end = b.y - b.height / 2;
    const y1 = rows[a.row].bottom + 22,
      y2 = rows[b.row].top - 24;
    const points = [
      { x: a.x, y: start },
      { x: a.x, y: y1 },
    ];
    if (b.row !== a.row + 1) {
      const x = Math.max(
        8,
        Math.min(
          lanes.length * pitch - 8,
          (a.lane + (a.lane <= b.lane ? 1 : 0)) * pitch + ((i % 3) - 1) * 5,
        ),
      );
      points.push({ x, y: y1 }, { x, y: y2 });
    }
    points.push({ x: b.x, y: y2 }, { x: b.x, y: end });
    const w = Math.min(190, (e.Label?.length || 0) * 13 + 16);
    const sx = points[points.length - 3].x;
    return {
      points,
      x:
        sx === b.x
          ? b.x
          : b.x +
            Math.sign(sx - b.x) * Math.min(Math.abs(sx - b.x) / 2, w / 2 + 20),
      y: y2,
      width: w,
    };
  });
  return { lanes, pitch, width: pitch * lanes.length, height: top, paths };
}
