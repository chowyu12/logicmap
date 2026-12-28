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
  ].map((n, i) => ({
    ...n,
    ID: i + 1,
    ServiceLane: ["web", "web", "inventory", "web", "billing"][i],
  }));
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

test("RPC service lanes and return labels survive stage expansion", () => {
  const Nodes = [
    { ID: 1, ServiceLane: "front", RPC: "demo.A.Read", Callee: "worker" },
    { ID: 2, ServiceLane: "worker", Kind: "返回结果" },
    { ID: 3, ServiceLane: "front", Kind: "返回结果" },
  ];
  const Edges = [
    { From: 1, To: 2, Transfer: "call", Label: "" },
    { From: 2, To: 3, Transfer: "return", Label: "是" },
  ];
  const g = {
    CoreFlow: { Nodes, Edges, Entry: 1 },
    StageFlow: { Nodes: Nodes.map((n) => ({ ...n, Steps: [n.ID] })), Edges },
  };
  for (const open of [0, 2]) {
    const view = stageView(g, open);
    const boxes = Nodes.map((n) => ({
      x: 0,
      y: n.ID * 100,
      width: 244,
      height: 70,
    }));
    const layout = workflowLayout(
      { node: (id) => boxes[id - 1] },
      view.Nodes,
      view.Edges,
    );
    assert.deepEqual(
      layout.lanes.map((l) => l.label),
      ["front", "worker"],
    );
    assert.deepEqual(
      boxes.map((p) => p.lane),
      [0, 1, 0],
    );
    assert.deepEqual(
      layout.paths.map((p) => p.label),
      ["gRPC 调用", "是 · 返回结果"],
    );
  }
});
test("alternative returns land separately on the same caller response", () => {
  const nodes = [
    { ID: 1, ServiceLane: "web" },
    { ID: 2, ServiceLane: "worker" },
    { ID: 3, ServiceLane: "worker" },
    { ID: 4, ServiceLane: "web" },
  ];
  const edges = [2, 3].map((From) => ({ From, To: 4, Transfer: "return" }));
  const boxes = nodes.map((n) => ({
    width: 248,
    height: 60,
    x: 0,
    y: n.ID * 80,
  }));
  const { paths } = workflowLayout(
    { node: (id) => boxes[id - 1] },
    nodes,
    edges,
  );
  assert.notEqual(paths[0].points.at(-1).x, paths[1].points.at(-1).x);
  assert.notEqual(paths[0].y, paths[1].y);
});
import { workflowRanks } from "./workflow-layout.js";
test("serial dispatch pairs and parallel tasks resume at the join", () => {
  const nodes = [
    "web",
    "stock",
    "web",
    "web",
    "web",
    "price",
    "stock",
    "web",
  ].map((ServiceLane, i) => ({ ID: i + 1, ServiceLane }));
  const edges = [
    [1, 2, "call"],
    [2, 3, "return"],
    [3, 4],
    [3, 5],
    [4, 6, "call"],
    [5, 7, "call"],
    [6, 8, "return"],
    [7, 8, "return"],
  ].map(([From, To, Transfer]) => ({ From, To, Transfer }));
  const ranks = workflowRanks(nodes, edges, true);
  const boxes = nodes.map((n, i) => ({
    width: 180,
    height: 55,
    x: i,
    y: ranks[i],
  }));
  const layout = workflowLayout(
    { node: (id) => boxes[id - 1] },
    nodes,
    edges,
    true,
  );
  assert.equal(boxes[0].y, boxes[1].y);
  assert.equal(boxes[5].y, boxes[6].y);
  assert.ok(boxes[7].y > boxes[6].y);
  assert.equal(layout.paths[0].points.length, 2);
  assert.notEqual(
    layout.paths[6].points.at(-1).x,
    layout.paths[7].points.at(-1).x,
  );
});
test("loop exits after its calls", () => {
  const nodes = [{ Kind: "循环" }, {}, {}, {}];
  const edges = [
    { From: 1, To: 2, Label: "是" },
    { From: 1, To: 4, Label: "否" },
    { From: 2, To: 3 },
    { From: 3, To: 1 },
  ];
  assert.deepEqual(workflowRanks(nodes, edges, true), [0, 1, 2, 3]);
});
test("parallel requests to the same service share rows with their own receivers", () => {
  const nodes = ["web", "web", "web", "web", "worker", "worker", "web"].map(
    (ServiceLane, i) => ({ ID: i + 1, ServiceLane }),
  );
  const edges = [
    [1, 2],
    [1, 3],
    [1, 4],
    [2, 5, "call"],
    [3, 6, "call"],
    [4, 7],
    [5, 7, "return"],
    [6, 7, "return"],
  ].map(([From, To, Transfer]) => ({ From, To, Transfer }));
  const ranks = workflowRanks(nodes, edges, true);
  const boxes = nodes.map((n, i) => ({
    width: 180,
    height: 60,
    x: i,
    y: ranks[i],
  }));
  workflowLayout({ node: (id) => boxes[id - 1] }, nodes, edges, true);
  assert.equal(boxes[1].y, boxes[4].y);
  assert.equal(boxes[2].y, boxes[5].y);
  assert.ok(
    boxes[4].y < boxes[5].y &&
      boxes[5].y < boxes[3].y &&
      boxes[3].y < boxes[6].y,
  );
});

test("early exit labels stay at the condition instead of stacking at a shared return", () => {
  const nodes = ["判断", "判断", "处理", "结束"].map((Kind, i) => ({
    ID: i + 1, Kind, ServiceLane: "entry",
  }));
  const cards = nodes.map((_, i) => ({width: 212, height: 60, x: 0, y: i}));
  const edges = [
    {From: 1, To: 4, Label: "是"}, {From: 1, To: 2, Label: "否"},
    {From: 2, To: 4, Label: "是"}, {From: 2, To: 3, Label: "否"},
  ];
  const {paths} = workflowLayout({node: id=>cards[id-1]}, nodes, edges, true);
  assert.ok(paths[0].y < paths[2].y);
  assert.ok(Math.abs(paths[0].x - paths[1].x) > paths[0].width);
});

test("service outcomes leave separate ports at the decision", () => {
  const nodes = ["判断", "gRPC", "结束"].map((Kind, i) => ({
    Kind, ID: i + 1, ServiceLane: "a",
  }));
  const boxes = nodes.map((_, i) => ({width: 212, height: 60, x: 0, y: i}));
  const edges = [
    {From: 1, To: 3, Label: "是", Outcome: "返回空字段"},
    {From: 1, To: 2, Label: "否", Outcome: "查询记录"},
    {From: 2, To: 3},
  ];
  const {paths: [yes, no]} = workflowLayout({node: id => boxes[id-1]}, nodes, edges, true);
  assert.equal(yes.label, "是 · 返回空字段");
  assert.equal(no.label, "否 · 查询记录");
  assert.equal(yes.y, no.y);
  assert.ok(yes.x - yes.width / 2 > no.x + no.width / 2);
  assert.ok(yes.y < boxes[1].y - boxes[1].height / 2);
});
