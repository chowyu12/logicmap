// The report is still navigable via anchors if scripting is disabled.
// Only layout code is embedded. All user strings come from escaped HTML.
function renderWorkflow() {
  const articles = [...document.querySelectorAll("article")];
  const diagram = document.querySelector("#diagram");
  const edges = [];
  const nodes = articles.map((article, i) => {
    const ID = i + 1;
    for (const link of article.querySelectorAll('a[href^="#s"]')) {
      edges.push({
        From: ID,
        To: +link.hash.slice(2),
        Label: link.dataset.label,
        Transfer: link.dataset.transfer,
      });
    }
    return {
      ID,
      Kind: article.dataset.kind,
      ServiceLane: article.dataset.service,
      Resource: article.dataset.external === "true",
    };
  });
  // Rank the forward DAG. Keep loopbacks in the drawing.
  const out = nodes.map(() => []),
    state = [],
    order = [],
    rank = nodes.map(() => 0);
  for (const e of edges) out[e.From - 1].push(e.To - 1);
  const visit = (i) => {
    if (state[i]) return;
    state[i] = 1;
    for (const j of out[i]) visit(j);
    order.push(i);
  };
  nodes.forEach((_, i) => visit(i));
  const done = new Set();
  for (const i of order.reverse()) {
    done.add(i);
    for (const j of out[i])
      if (!done.has(j)) rank[j] = Math.max(rank[j], rank[i] + 1);
  }
  const cards = articles.map((a, i) => {
    const card = document.createElement("a");
    card.href = "#" + a.id;
    card.dataset.role = a.dataset.role;
    const cap = document.createElement("small");
    cap.textContent =
      i +
      1 +
      " · " +
      a.dataset.kind +
      (a.dataset.candidate === "true" ? " · 候选" : "");
    card.append(cap, a.querySelector("h3").textContent);
    diagram.append(card);
    return card;
  });
  const boxes = cards.map((c, i) => ({
    width: c.offsetWidth,
    height: c.offsetHeight,
    x: i,
    y: rank[i],
  }));
  const { lanes, pitch, width, height, paths } = workflowLayout(
    { node: (id) => boxes[id - 1] },
    nodes,
    edges,
  );
  diagram.style.width = width + "px";
  diagram.style.height = height + "px";
  lanes.forEach((lane, i) => {
    const b = document.createElement("b");
    b.textContent = lane.label;
    b.style.left = i * pitch + "px";
    b.style.width = pitch + "px";
    diagram.append(b);
  });
  cards.forEach((c, i) => {
    const p = boxes[i];
    c.style.left = p.x - p.width / 2 + "px";
    c.style.top = p.y - p.height / 2 + "px";
  });
  const svg = document.querySelector("#routes");
  svg.setAttribute("width", width);
  svg.setAttribute("height", height);
  const draw = (name, attrs) => {
    const el = document.createElementNS(svg.namespaceURI, name);
    for (const [key, value] of Object.entries(attrs))
      el.setAttribute(key, value);
    svg.append(el);
    return el;
  };
  paths.forEach(({ points, x, y, label, color }, i) => {
    draw("polyline", {
      points: points.map((p) => p.x + "," + p.y).join(" "),
      fill: "none",
      stroke: color || "#8294ad",
      "stroke-dasharray": edges[i].Transfer === "return" ? "6 4" : "none",
      "stroke-width": color ? 2.6 : 1.7,
      "marker-end": "url(#arrow)",
    });
    if (label)
      draw("text", {
        x,
        y: y + 4,
        "text-anchor": "middle",
        "font-size": 12,
        stroke: "white",
        "stroke-width": 5,
        "paint-order": "stroke",
        fill: color || "#2856a5",
      }).textContent = label;
  });
}
renderWorkflow();
