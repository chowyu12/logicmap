import test from "node:test";
import assert from "node:assert/strict";
import { callerGraph, matchesAccess } from "./caller-flow.js";

function path(name, repo = 0) {
  const site = {
    Name: name,
    Repo: repo,
    Root: 0,
    Path: "checkout" + repo + "/store.go",
    Line: 8,
  };
  return {
    Path: "/items",
    Method: "POST",
    Nodes: [{ ...site, Line: 3 }],
    Edges: [{ RPC: "catalog.Store.Sync", To: 1 }],
    Access: {
      Operation: "UPDATE",
      Read: true,
      Write: false,
      Site: site,
      Roles: ["筛选"],
    },
  };
}
const repos = [0, 1, 2].map((i) => ({
  Modules: [{ Path: "checkout" + i, Name: i === 2 ? "other" : "shop" }],
}));
const table = {
  Database: { Table: "items", Column: "id" },
  Repositories: repos,
};
test("field roles override statement verb and same-module copies merge", () => {
  const g = callerGraph(
    [path("Save"), path("Save", 1), path("Save", 2)],
    table,
  );
  assert.equal(g.rows.length, 2);
  assert.equal(g.rows[0].paths.length, 2);
  assert.ok(
    g.rows.every((r) => r.kind === "read" && r.resource === "items.id"),
  );
});
test("one RPC branches to reads and writes, other routes do not acquire its writes", () => {
  const read = path("Find"),
    write = path("Save"),
    other = path("Find");
  other.Path = "/find";
  write.Access.Write = true;
  const g = callerGraph([read, write, other], table);
  const rpc = g.nodes.filter((n) => n.type === "rpc");
  assert.deepEqual(rpc.map((n) => n.rows.length).sort(), [1, 2]);
  const mixed = g.nodes.find((n) => n.type === "both");
  assert.deepEqual(
    mixed.rows.map((i) => g.rows[i].route),
    ["POST /items"],
  );
  for (const mode of ["read", "write", "both"])
    assert.ok(matchesAccess(mixed.type, mode));
  assert.ok(!matchesAccess("read", "both"));
});
test("Redis keys, expiry policies and commands stay separate", () => {
  const paths = ["a", "b", "a", "a"].map((Key, i) => {
    const p = path("Store", i === 3 ? 1 : 0);
    p.Redis = {
      Key,
      Operation: "SET",
      Write: true,
      TTL: i === 2 ? "20s" : "10s",
      Site: p.Access.Site,
    };
    delete p.Access;
    return p;
  });
  const g = callerGraph(paths, { Redis: { Prefix: "x" }, Repositories: repos });
  assert.equal(g.rows.length, 3);
  assert.equal(g.nodes.filter((n) => n.type === "write").length, 3);
});
test("client-only and unknown implementations cannot infer access from method names", () => {
  const p = path("Write");
  delete p.Access;
  p.Edges[0].To = -1;
  const g = callerGraph([p], { RPC: "catalog.Store.Sync" });
  assert.equal(g.rows[0].kind, "unknown");
  assert.match(g.rows[0].title, /客户端/);
  p.Edges = [];
  const report = { Function: p.Nodes[0] };
  assert.equal(callerGraph([p], report).rows[0].kind, "unknown");
  p.Effects = [
    { Read: true, System: "Redis", Operation: "GET" },
    { Write: true, System: "SQL", Operation: "UPDATE" },
  ];
  assert.equal(callerGraph([p], report).rows[0].kind, "both");
});

test("caller SQL preserves predicate variants and unknown groups", () => {
  const query = (filter) => {
    const p = path("Load");
    delete p.Access;
    p.Query = {
      Tables: ["items"],
      Filters: [filter],
      SQL: "SELECT id FROM items WHERE " + filter,
      FlowLines: [filter],
    };
    return p;
  };
  const a = query("id=?"),
    b = query("name=?"),
    unknown = query("");
  unknown.Query = { FlowLines: ["unknown"] };
  const graph = callerGraph([a, structuredClone(a), b, unknown], {
    Repositories: repos,
  });
  assert.equal(graph.rows.length, 3);
  assert.equal(graph.nodes.filter((n) => n.type === "read").length, 2);
  assert.equal(graph.nodes.filter((n) => n.type === "unknown").length, 1);
  assert.equal(
    graph.rows.find((r) => r.query.SQL === a.Query.SQL).paths.length,
    2,
  );
});
