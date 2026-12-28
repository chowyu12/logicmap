// Restore original core edges only where a stage is expanded. Keep other
// stages contracted, including the completion edge of a summarized loop.
export function stageView(g, open = 0) {
  const stage = g.StageFlow,
    core = g.CoreFlow;
  const nodes = [],
    edges = [],
    map = [],
    owner = [];
  for (const s of stage.Nodes) {
    if (s.ID !== open)
      nodes.push({ ...s, ID: nodes.length + 1, StageID: s.ID });
    for (const id of s.Steps) {
      if (s.ID === open)
        nodes.push({
          ...core.Nodes[id - 1],
          ID: nodes.length + 1,
          StageID: s.ID,
          CoreID: id,
        });
      map[id] = nodes.length;
      owner[id] = s;
    }
  }
  // Multiple core exits can share one contracted continuation, including
  // after a guard has been grouped with a return or storage operation.
  const plain = new Set(
    (stage.Edges || []).filter((e) => !e.Label).map((e) => e.From + ":" + e.To),
  );
  const seen = new Set();
  for (const e of core.Edges || []) {
    const from = owner[e.From],
      to = owner[e.To];
    if (from === to && from.ID !== open && from.Steps.length > 1) continue;
    const link = {
      From: map[e.From],
      To: map[e.To],
      Label:
        (plain.has(from.ID + ":" + to.ID) ||
          ["批量处理", "条件处理"].includes(from.Kind)) &&
        from.ID !== open
          ? ""
          : e.Label,
    };
    if (e.Transfer) link.Transfer = e.Transfer;
    const key = JSON.stringify(link);
    if (!seen.has(key)) edges.push(link);
    seen.add(key);
  }
  return {
    Nodes: nodes,
    Edges: edges,
    Entry: map[core.Entry],
    Partial: stage.Partial,
    Reasons: stage.Reasons,
    StageCount: stage.Nodes.length,
    Open: open,
  };
}
