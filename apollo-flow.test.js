import test from "node:test";
import assert from "node:assert/strict";
import { callerGraph } from "./caller-flow.js";

function path(
  route,
  services,
  operation = "",
  filters = ["id = ?"],
  namespace = "orders",
) {
  return {
    Method: "GET",
    Path: route,
    Edges: services.map((RPC) => ({ RPC })),
    Apollo: {
      Key: "routing.*",
      Namespace: namespace,
      Source: "app.yaml",
      Site: { Name: "Lookup", Path: "repo.go" },
      Read: "Config（read.go:1）",
      Query:
        operation === null
          ? undefined
          : { Operation: operation, Tables: ["orders"], Filters: filters },
    },
  };
}

test("merge repeated checkouts and shared suffixes while retaining both routes to a service", () => {
  const direct = path("/a", ["Data.Read"]);
  const copy = structuredClone(direct);
  copy.Apollo.Read = "Config（read.go:23）";
  const g = callerGraph([
    direct,
    copy,
    path("/a", ["Index.List", "Data.Read"]),
    path("/b", ["Index.List", "Data.Read"]),
  ]);
  assert.equal(g.rows.length, 3);
  assert.equal(g.rows.find((r) => r.rpc.length === 1).paths.length, 2);
  assert.equal(g.nodes.find((n) => n.title === "Read").rows.length, 3);
  assert.equal(g.links.find((l) => l.from.title === "List").rows.length, 2);
  assert.equal(
    g.links.find((l) => l.from.title === "/a" && l.to.title === "Read").rows
      .length,
    1,
  );
});
test("only the updating API can reach the write, including with a shared read", () => {
  const read = (r) => path(r, ["Data.Load"], "", ["id = ? FOR UPDATE"]);
  const g = callerGraph([
    read("/a"),
    read("/b"),
    path("/a", ["Data.Load"], "UPDATE"),
  ]);
  assert.equal(g.nodes.filter((n) => n.type === "config").length, 2);
  assert.match(g.nodes.find((n) => n.type === "read").tag, /锁定读/);
  const writes = g.nodes.find((n) => n.type === "write").rows;
  assert.deepEqual(
    writes.map((i) => g.rows[i].route),
    ["GET /a"],
  );
});
test("keep different filters, namespaces and config-only paths distinct", () => {
  const g = callerGraph([
    path("/a", []),
    path("/a", [], "", ["id > ?"]),
    path("/a", [], null),
    path("/a", [], null, [], "shared"),
  ]);
  assert.equal(g.rows.length, 4);
  assert.equal(g.nodes.filter((n) => n.type === "read").length, 2);
  assert.equal(g.rows.filter((r) => r.kind === "config").length, 2);
  assert.deepEqual(callerGraph([]).nodes, []);
});
