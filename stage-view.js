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
  const seen = new Set();
  for (const e of core.Edges || []) {
    const from = owner[e.From],
      to = owner[e.To];
    if (from === to && from.ID !== open && from.Steps.length > 1) continue;
    const link = {
      From: map[e.From],
      To: map[e.To],
      Label: from.Kind === "批量处理" && from.ID !== open ? "" : e.Label,
    };
    const key = JSON.stringify(link);
    if (!seen.has(key)) edges.push(link);
    seen.add(key);
  }
  return {
    Nodes: nodes,
    Edges: edges,
    Entry: map[core.Entry],
    Partial: stage.Partial,
    StageCount: stage.Nodes.length,
    Open: open,
  };
}
