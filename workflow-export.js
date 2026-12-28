// The report is still navigable via anchors if scripting is disabled.
// Only layout code is embedded. All user strings come from escaped HTML.
function renderWorkflow() {
  const articles = [...document.querySelectorAll("article")];
  const diagram = document.querySelector("#diagram");
  const overview = diagram.dataset.overview === "true";
  const edges = [];
  const nodes = articles.map((article, i) => {
    const ID = i + 1;
    for (const link of article.querySelectorAll('a[href^="#s"]')) {
      edges.push({
        From: ID,
        To: +link.hash.slice(2),
        Label: link.dataset.label,
        Outcome: link.dataset.outcome,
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
  const rank = workflowRanks(nodes, edges, overview);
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
    if (overview) {
      if (a.dataset.kind === "仅客户端") {
        card.style.borderColor = "#d99840";
        card.style.background = "#fff5e2";
      }
      card.style.width = "212px";
      card.style.padding = "7px 10px";
    }
    card.append(
      cap,
      overview
        ? serviceLabel(a.dataset.text)
        : a.querySelector("h3").textContent,
    );
    const guard = a.querySelector(".guards summary");
    if (guard) {
      const note = document.createElement("small");
      note.textContent = "＋ " + guard.textContent;
      card.append(note);
      card.onclick = () => (guard.parentElement.open = true);
    }
    const facts = a.querySelector(".queryFacts");
    if (facts) {
      card.append(facts.cloneNode(true));
      card.style.width = "254px";
    }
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
    overview,
  );
  diagram.style.width = width + "px";
  diagram.style.height = height + "px";
  lanes.forEach((lane, i) => {
    const b = document.createElement("b");
    if (overview) {
      const title = document.createElement("span");
      title.textContent = lane.label;
      title.style.cssText =
        "position:absolute;top:var(--lane-top,0);text-align:center;background:white;z-index:3;padding:7px 0;overflow:hidden;white-space:nowrap;text-overflow:ellipsis";
      title.style.width = pitch + "px";
      title.style.left = i * pitch + "px";
      diagram.append(title);
    } else b.textContent = lane.label;
    b.style.left = i * pitch + "px";
    b.style.width = pitch + "px";
    diagram.append(b);
  });
  if (overview) {
    const viewport = diagram.parentElement;
    viewport.onscroll = () =>
      diagram.style.setProperty("--lane-top", viewport.scrollTop + "px");
  }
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
        "font-size": edges[i].Outcome?.length > 6 ? 11 : 12,
        stroke: "white",
        "stroke-width": 5,
        "paint-order": "stroke",
        fill: color || "#2856a5",
      }).textContent = label;
  });
}
renderWorkflow();
