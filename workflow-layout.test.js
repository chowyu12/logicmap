import test from "node:test";
import assert from "node:assert/strict";
import { workflowLayout } from "./workflow-layout.js";
import { stageView } from "./stage-view.js";
test("lane routes avoid cards, including a loop and a bypass", () => {
  const nodes = [
    { Kind: "入口" },
    { Kind: "判断" },
    { Kind: "Redis", Resource: {} },
    { Kind: "返回结果" },
    { Kind: "数据库写入", Database: {} },
  ].map((n, i) => ({ ...n, ID: i + 1 }));
  const edges = [
    [1, 2],
    [2, 3],
    [2, 4],
    [3, 5],
    [5, 2],
  ].map(([From, To]) => ({ From, To }));
  const cards = nodes.map((_, i) => ({
    width: 248,
    height: 70 + i * 11,
    x: i * 90,
    y: [0, 1, 2, 2, 3][i] * 80,
  }));
  const layout = workflowLayout({ node: (id) => cards[id - 1] }, nodes, edges);
  assert.equal(layout.lanes.length, 3);
  for (const path of layout.paths) {
    for (let i = 1; i < path.points.length; i++) {
      const a = path.points[i - 1],
        b = path.points[i];
      assert.ok(a.x === b.x || a.y === b.y);
      for (const c of cards) {
        assert.ok(
          Math.max(a.x, b.x) <= c.x - c.width / 2 ||
            Math.min(a.x, b.x) >= c.x + c.width / 2 ||
            Math.max(a.y, b.y) <= c.y - c.height / 2 ||
            Math.min(a.y, b.y) >= c.y + c.height / 2,
        );
      }
    }
  }
});
test("opening a folded guard restores both branches", () => {
  const g = {
    StageFlow: {
      Nodes: [
        { ID: 1, Kind: "条件处理", Steps: [1, 2] },
        { ID: 2, Kind: "Redis", Steps: [3] },
      ],
    },
    CoreFlow: {
      Entry: 1,
      Nodes: [{ ID: 1 }, { ID: 2 }, { ID: 3 }],
      Edges: [
        { From: 1, To: 2, Label: "是" },
        { From: 1, To: 3, Label: "否" },
        { From: 2, To: 3, Label: "" },
      ],
    },
  };
  assert.deepEqual(stageView(g).Edges, [{ From: 1, To: 2, Label: "" }]);
  assert.deepEqual(stageView(g, 1).Edges, g.CoreFlow.Edges);
});
test("a guard merged into a resource has one continuation", () => {
  const g = {
    StageFlow: {
      Nodes: [
        { ID: 1, Kind: "数据库写入", Steps: [1, 2] },
        { ID: 2, Kind: "返回结果", Steps: [3] },
      ],
      Edges: [{ From: 1, To: 2, Label: "" }],
    },
    CoreFlow: {
      Entry: 1,
      Nodes: [{ ID: 1 }, { ID: 2 }, { ID: 3 }],
      Edges: [
        { From: 1, To: 2, Label: "是" },
        { From: 1, To: 3, Label: "否" },
        { From: 2, To: 3, Label: "" },
      ],
    },
  };
  assert.deepEqual(stageView(g).Edges, g.StageFlow.Edges);
  assert.deepEqual(stageView(g, 1).Edges, g.CoreFlow.Edges);
});
