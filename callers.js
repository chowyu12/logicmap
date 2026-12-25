import { invoke } from "@tauri-apps/api/core";
import "./callers.css";

function esc(value) {
  const span = document.createElement("span");
  span.textContent = value;
  return span.innerHTML;
}
function render(report, body) {
  const { Roots, Repositories, Matches, Function: fn } = report;
  const target = report.Database;
  const where = (n) => esc(Roots[n.Root] + "/" + n.Path + ":" + n.Line);
  const steps = (p) =>
    p.Nodes.map((n, i) => {
      const e = p.Edges[i];
      return `<div class="hop"><b>${esc(n.Name)}</b><small>${where(n)}</small>
 ${e ? `<p>↓ L${e.Line} · ${e.RPC ? "gRPC · " + esc(e.RPC) : e.Kind === "interface" ? "接口实现" : "Go 调用"} ${e.Candidate ? "<em>候选</em>" : ""}${e.To < 0 ? " · 服务实现未解析" : ""}</p>${e.Registration ? "<small>服务注册 · " + where(e.Registration) + "</small>" : ""}` : ""}</div>`;
    }).join("");
  body.innerHTML = `<h3>${target ? esc([target.Table, target.Column].filter(Boolean).join(".")) : fn ? esc(fn.Name) : esc(report.RPC)} · ${report.MatchedAPIs} 个 HTTP API</h3>
 ${fn ? "<small>" + where(fn) + "</small>" : ""}
 <p>全工作区 · ${report.TotalAPIs} 个 API · ${report.Visited} 个可达函数 · ${report.MissingEntries} 个入口和 ${report.Gaps} 处调用未解析</p>
 ${report.Warnings?.length ? "<details><summary>扫描警告</summary>" + esc(report.Warnings.join(" / ")) + "</details>" : ""}
 ${Matches.length ? "<small>按入口和命中位置展示路径。候选表示存在推断或多个可能实现。</small>" : "未找到可静态追踪的调用路径。请检查入口、依赖和生成代码是否都在工作区。"}`;
  for (const p of Matches) {
    const a = p.Access;
    const repo = Repositories[p.Repo];
    const item = document.createElement("details");
    item.innerHTML = `<summary>${a ? `<b>${a.Read ? (a.Write ? "读写" : "读") : "写"} · ${esc(a.Operation)}</b> ${esc(a.Roles.join("、"))}　` : ""}<b>${esc(p.Method)}</b> ${esc(p.Path)} ${p.Candidate ? "<em>候选</em>" : ""}<small>${esc(Roots[repo.Root] + (repo.Path === "." ? "" : "/" + repo.Path))} · ${p.Edges.length} 次调用</small></summary>`;
    item.ontoggle = () => {
      if (!item.open) return;
      item.ontoggle = null;
      item.insertAdjacentHTML(
        "beforeend",
        (p.Registration
          ? "<small>路由注册 · " + where(p.Registration) + "</small>"
          : "") +
          steps(p) +
          (a
            ? `<div class="hop"><b>${esc(a.Operation)} · ${esc(target.Table)} · ${esc(a.Roles.join("、"))}</b><small>SQL 调用点 · ${where(a.Site)}</small></div>`
            : ""),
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
 <form><select aria-label="查询类型"><option value="rpc">gRPC 方法</option><option value="name">Go 函数</option><option value="table">数据库表 / 字段</option></select>
 <input required aria-label="查询目标"><input hidden placeholder="字段名（可选）" aria-label="字段名"><select hidden aria-label="读写类型"><option value="">全部读写</option><option value="read">读取</option><option value="write">写入</option></select><button class="primary">反查</button></form>
 <div class="results">输入完整方法名或唯一的服务名和方法名。也可以从调用链或函数图直接反查。</div>`;
  document.body.append(panel);
  const input = panel.querySelector("input"),
    select = panel.querySelector("select"),
    body = panel.querySelector(".results"),
    submit = panel.querySelector("form button");
  const column = panel.querySelector("input[hidden]"),
    access = panel.querySelector("select[hidden]");
  const close = () => {
    panel.close();
    panel.remove();
  };
  panel.querySelector("button").onclick = close;
  panel.oncancel = close;
  panel.onkeydown = (e) => e.stopPropagation();
  select.onchange = () => {
    const db = select.value === "table";
    column.hidden = access.hidden = !db;
    body.textContent = db
      ? "输入表名，可按字段和读写类型筛选。仅展示静态可追踪的路径，动态 SQL 可能遗漏。"
      : "输入 gRPC 方法或 Go 函数名。";
    input.placeholder = db
      ? "数据库表名"
      : select.value === "rpc"
        ? "例如 inventory.Stock.Reserve"
        : "例如 (*Store).Reserve";
    input.value = "";
    input.focus();
  };
  select.value = initial.table ? "table" : initial.name ? "name" : "rpc";
  select.onchange();
  input.value = initial.table || initial.rpc || initial.name || "";
  panel.querySelector("form").onsubmit = async (e) => {
    e.preventDefault();
    const value = input.value.trim();
    if (!value || submit.disabled) return;
    const args =
      select.value === "name" && value === initial.name
        ? initial
        : { [select.value]: value };
    column.disabled =
      access.disabled =
      submit.disabled =
      input.disabled =
      select.disabled =
        true;
    body.textContent = "正在分析工作区内所有 HTTP 入口…";
    try {
      render(
        JSON.parse(
          await (select.value === "table"
            ? invoke("database_callers", {
                table: value,
                column: column.value.trim(),
                access: access.value,
              })
            : invoke("api_callers", args)),
        ),
        body,
      );
    } catch (err) {
      body.textContent = String(err);
    } finally {
      column.disabled =
        access.disabled =
        submit.disabled =
        input.disabled =
        select.disabled =
          false;
      body.scrollTop = 0;
    }
  };
  panel.showModal();
  input.focus();
  if (input.value) panel.querySelector("form").requestSubmit();
}
