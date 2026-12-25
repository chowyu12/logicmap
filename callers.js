import { invoke } from "@tauri-apps/api/core";
import "./callers.css";

function esc(value) {
  const span = document.createElement("span");
  span.textContent = value;
  return span.innerHTML;
}
function render(report, body) {
  const { Roots, Repositories, Matches, Function: fn } = report;
  const where = (n) => esc(Roots[n.Root] + "/" + n.Path + ":" + n.Line);
  const steps = (p) =>
    p.Nodes.map((n, i) => {
      const e = p.Edges[i];
      return `<div class="hop"><b>${esc(n.Name)}</b><small>${where(n)}</small>
 ${e ? `<p>↓ L${e.Line} · ${e.RPC ? "gRPC · " + esc(e.RPC) : e.Kind === "interface" ? "接口实现" : "Go 调用"} ${e.Candidate ? "<em>候选</em>" : ""}${e.To < 0 ? " · 服务实现未解析" : ""}</p>${e.Registration ? "<small>服务注册 · " + where(e.Registration) + "</small>" : ""}` : ""}</div>`;
    }).join("");
  body.innerHTML = `<h3>${fn ? esc(fn.Name) : esc(report.RPC)} · ${Matches.length} 个 HTTP API</h3>
 ${fn ? "<small>" + where(fn) + "</small>" : ""}
 <p>全工作区 · ${report.TotalAPIs} 个 API · ${report.Visited} 个可达函数 · ${report.MissingEntries} 个入口和 ${report.Gaps} 处调用未解析</p>
 ${report.Warnings?.length ? "<details><summary>扫描警告</summary>" + esc(report.Warnings.join(" / ")) + "</details>" : ""}
 ${Matches.length ? "<small>每个入口展示一条路径。候选表示存在推断或多个可能实现。</small>" : "未找到可静态追踪的调用路径。请检查入口、依赖和生成代码是否都在工作区。"}`;
  for (const p of Matches) {
    const repo = Repositories[p.Repo];
    const item = document.createElement("details");
    item.innerHTML = `<summary><b>${esc(p.Method)}</b> ${esc(p.Path)} ${p.Candidate ? "<em>候选</em>" : ""}<small>${esc(Roots[repo.Root] + (repo.Path === "." ? "" : "/" + repo.Path))} · ${p.Edges.length} 次调用</small></summary>`;
    item.ontoggle = () => {
      if (!item.open) return;
      item.ontoggle = null;
      item.insertAdjacentHTML(
        "beforeend",
        (p.Registration
          ? "<small>路由注册 · " + where(p.Registration) + "</small>"
          : "") + steps(p),
      );
    };
    body.append(item);
    item.open = Matches.length === 1;
  }
}
export function openCallers(initial = {}) {
  const panel = document.createElement("dialog");
  panel.id = "callers";
  panel.innerHTML = `<div><h2>反查 HTTP API</h2><button type="button">关闭</button></div>
 <form><select aria-label="查询类型"><option value="rpc">gRPC 方法</option><option value="name">Go 函数</option></select>
 <input required aria-label="查询目标"><button class="primary">反查</button></form>
 <div class="results">输入完整方法名或唯一的服务名和方法名。也可以从调用链或函数图直接反查。</div>`;
  document.body.append(panel);
  const input = panel.querySelector("input"),
    select = panel.querySelector("select"),
    body = panel.querySelector(".results"),
    submit = panel.querySelector("form button");
  const close = () => {
    panel.close();
    panel.remove();
  };
  panel.querySelector("button").onclick = close;
  panel.oncancel = close;
  panel.onkeydown = (e) => e.stopPropagation();
  select.onchange = () => {
    input.placeholder =
      select.value === "rpc"
        ? "例如 inventory.Stock.Reserve"
        : "例如 (*Store).Reserve";
    input.value = "";
    input.focus();
  };
  select.value = initial.name ? "name" : "rpc";
  select.onchange();
  input.value = initial.rpc || initial.name || "";
  panel.querySelector("form").onsubmit = async (e) => {
    e.preventDefault();
    const value = input.value.trim();
    if (!value || submit.disabled) return;
    const args =
      select.value === "name" && value === initial.name
        ? initial
        : { [select.value]: value };
    submit.disabled = input.disabled = select.disabled = true;
    body.textContent = "正在分析工作区内所有 HTTP 入口…";
    try {
      render(JSON.parse(await invoke("api_callers", args)), body);
    } catch (err) {
      body.textContent = String(err);
    } finally {
      submit.disabled = input.disabled = select.disabled = false;
      body.scrollTop = 0;
    }
  };
  panel.showModal();
  input.focus();
  if (input.value) panel.querySelector("form").requestSubmit();
}
