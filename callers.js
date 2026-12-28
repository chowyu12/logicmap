import { openAI } from "./ai.js";
import { invoke } from "@tauri-apps/api/core";
import "./callers.css";
import "./caller-flow.css";
import { mountCallerFlow } from "./caller-flow.js";

function esc(value) {
  const span = document.createElement("span");
  span.textContent = value;
  return span.innerHTML;
}
function render(report, body, onConfig) {
  const { Roots, Repositories, Matches, Function: fn } = report;
  const target = report.Database;
  const redis = report.Redis;
  const apollo = report.Apollo;
  const operation = (a) =>
    a.Query ? a.Query.Operation || "SELECT" : "配置读取";
  const configHop = (
    a,
  ) => `<div class="hop apolloHop"><b>配置依赖 · ${esc(a.Namespace)} / ${esc(a.Key)}</b>
    <p>${esc(a.Read)}</p><small>${esc(a.Source)} · 使用于 ${where(a.Site)}</small></div>`;
  const queryHop = (
    db,
  ) => `<div class="hop"><b>${esc(db.Operation || "SELECT")} · ${esc(db.Instance || "数据库")} · ${esc(db.Tables.join("、"))}</b>
    ${db.FlowLines.map((line) => `<p>${esc(line)}</p>`).join("")}
    ${db.Evidence.filter((n) => n.Name === "执行查询" || n.Name === "执行 SQL")
      .map((n) => `<small>${esc(n.Name)} · ${where(n)}</small>`)
      .join("")}</div>`;
  const where = (n) => esc(Roots[n.Root] + "/" + n.Path + ":" + n.Line);
  const steps = (p) =>
    p.Nodes.map((n, i) => {
      const e = p.Edges[i];
      const dep = p.Apollo && i === p.Apollo.Before ? configHop(p.Apollo) : "";
      return `<div class="hop"><b>${esc(n.Name)}</b><small>${where(n)}</small>${dep}
 ${e ? `<p>↓ L${e.Line} · ${e.RPC ? "gRPC · " + esc(e.RPC) : e.Kind === "interface" ? "接口实现" : "Go 调用"} ${e.Candidate ? "<em>候选</em>" : ""}${e.To < 0 ? " · 服务实现未解析" : ""}</p>${e.Registration ? "<small>服务注册 · " + where(e.Registration) + "</small>" : ""}` : ""}</div>`;
    }).join("");
  body.innerHTML = `<h3>${apollo ? "Apollo · " + esc(apollo.Key) : redis ? (redis.ConfigKey ? "Redis 配置项 · " : redis.Prefix ? "Redis 前缀 · " : "Redis Key · ") + esc(redis.ConfigKey || redis.Key || redis.Prefix) : target ? esc([target.Table, target.Column].filter(Boolean).join(".")) : fn ? esc(fn.Name) : esc(report.RPC)} · ${report.MatchedAPIs} 个 HTTP API</h3>
 ${apollo ? `<p>按方法和路径去重 ${report.DistinctRoutes || 0} 条路由 · ${Matches.length} 条路径。同一路由在不同仓库分别保留。配置依赖标注读取与使用关系，初始化读取可能早于请求。前缀不能证明具体键已配置。</p>` : ""}
 ${fn ? "<small>" + where(fn) + "</small>" : ""}
 <p>全工作区 · ${report.TotalAPIs} 个 API · ${report.Visited} 个可达函数 · ${report.MissingEntries} 个入口和 ${report.Gaps} 处调用未解析</p>
 ${redis ? "<p>过期策略来自调用参数，非实时剩余 TTL。" + (report.UnknownKeys ? report.UnknownKeys + " 处 Redis 键无法确定，可按配置项查看关联路径。" : "") + "</p>" : ""}
 ${report.RedisIssues?.length ? `<details><summary>查看未确定的 Redis 键 · ${report.RedisIssues.length}</summary>${report.RedisIssues.map((r) => `<div class="hop"><b>${esc(r.Operation)} · ${esc(r.Key || "未知键")}</b><p>${esc(r.Evidence)}</p><small>${where(r.Site)}</small></div>`).join("")}</details>` : ""}
 ${report.Warnings?.length ? "<details><summary>扫描警告</summary>" + esc(report.Warnings.join(" / ")) + "</details>" : ""}
 ${Matches.length ? "<small>按入口和命中位置展示路径。候选表示存在推断或多个可能实现。</small>" : "未找到可静态追踪的调用路径。请检查入口、依赖和生成代码是否都在工作区。"}`;
  if (redis && !redis.ConfigKey) {
    const unresolved = body.querySelectorAll("details .hop");
    report.RedisIssues?.forEach((issue, i) => {
      for (const ref of issue.Configs || []) {
        const btn = document.createElement("button");
        btn.type = "button";
        btn.textContent = "按配置项反查 · " + ref.Item;
        btn.onclick = () => onConfig(ref.Item);
        unresolved[i].append(btn);
      }
    });
  }
  if (redis?.ConfigKey && Matches.length) {
    const values = new Set(
      Matches.map(({ Redis: r }) => r.Key + " · " + r.Evidence),
    );
    for (const label of values) {
      const line = document.createElement("p");
      line.textContent = label;
      body.append(line);
    }
  }
  function buildList(container) {
    for (const p of Matches) {
      const a = p.Access;
      const r = p.Redis;
      const action = r
        ? (r.Read ? (r.Write ? "读写" : "读取") : "写入") +
          " · " +
          esc(r.Operation)
        : "";
      const detail = r
        ? esc(r.Key) +
          " · " +
          esc(r.Expiry) +
          (r.TTL ? "（" + esc(r.TTL) + "）" : "")
        : "";
      const repo = Repositories[p.Repo];
      const item = document.createElement("details");
      item.innerHTML = `<summary>${p.Apollo ? `<b>${esc(operation(p.Apollo))} · ${esc(p.Apollo.Namespace)}</b>　` : ""}${r ? "<b>" + action + "</b>　" : ""}${a ? `<b>${a.Read ? (a.Write ? "读写" : "读") : "写"} · ${esc(a.Operation)}</b> ${esc(a.Roles.join("、"))}　` : ""}<b>${esc(p.Method)}</b> ${esc(p.Path)} ${p.Candidate ? "<em>候选</em>" : ""}${r ? "<small>" + detail + "</small>" : ""}<small>${esc(Roots[repo.Root] + (repo.Path === "." ? "" : "/" + repo.Path))} · ${p.Edges.length} 次调用</small></summary>`;
      item.ontoggle = () => {
        if (!item.open) return;
        item.ontoggle = null;
        item.insertAdjacentHTML(
          "beforeend",
          (p.Registration
            ? "<small>路由注册 · " + where(p.Registration) + "</small>"
            : "") +
            steps(p) +
            (p.Apollo?.Query ? queryHop(p.Apollo.Query) : "") +
            (p.Query
              ? queryHop({
                  ...p.Query,
                  Tables: p.Query.Tables || ["表名未确认"],
                }) +
                (p.Query.SQL
                  ? `<strong>${esc(p.Query.SQLKind)}</strong><pre class="am-sql">${esc(p.Query.SQL)}</pre>`
                  : "")
              : "") +
            (r
              ? `<div class="hop"><b>Redis · ${action}</b><p>${detail}</p>${r.Evidence ? "<p>" + esc(r.Evidence) + "</p>" : ""}<small>调用位置 · ${where(r.Site)}</small>${(r.Clients || []).map((n) => "<small>客户端实现参考 · " + esc(n.Name) + " · " + where(n) + "</small>").join("")}</div>`
              : "") +
            (a
              ? `<div class="hop"><b>${esc(a.Operation)} · ${esc(target.Table)} · ${esc(a.Roles.join("、"))}</b><small>SQL 调用点 · ${where(a.Site)}</small></div>`
              : ""),
        );
      };
      container.append(item);
      item.open = Matches.length === 1;
    }
  }
  if (Matches.length) {
    const list = document.createElement("details");
    const summary = document.createElement("summary");
    summary.textContent = "查看原始反查列表（" + Matches.length + " 条路径）";
    list.append(summary, ...Array.from(body.childNodes));
    list.ontoggle = () => {
      if (list.open) {
        list.ontoggle = null;
        buildList(list);
      }
    };
    const graph = document.createElement("div");
    body.append(graph, list);
    body.scrollTop = 0;
    mountCallerFlow(graph, report, (p, number) =>
      openAI({
        method: p.Method, url: p.Path, repo: p.Repo, name: fn.Name,
        index: fn.Root, path: fn.Path, line: fn.Line, number,
      }, p.Query.SQL),
    );
  }
}
export function openCallers(initial = {}) {
  const panel = document.createElement("dialog");
  panel.id = "callers";
  panel.innerHTML = `<div><h2>反查 HTTP API</h2><button type="button">关闭</button></div>
 <form><select aria-label="查询类型"><option value="rpc">gRPC 方法</option><option value="name">Go 函数</option><option value="table">数据库表 / 字段</option><option value="apollo">Apollo 配置项</option><option value="redisKey">Redis Key</option><option value="redisPrefix">Redis 前缀</option><option value="redisConfig">Redis 配置项</option></select>
 <input required aria-label="查询目标"><input hidden placeholder="字段名（可选）" aria-label="字段名"><select hidden aria-label="读写类型"><option value="">全部读写</option><option value="read">读取</option><option value="write">写入</option></select><button class="primary">反查</button>
 <fieldset hidden class="cfg apolloFields"><input aria-label="Apollo 命名空间" placeholder="命名空间（可选）"><input aria-label="本地配置环境" placeholder="本地环境（可选）"></fieldset>
 <fieldset hidden class="cfg redisFields"><input aria-label="配置环境" placeholder="环境（可选，如 test）"><input aria-label="配置来源" placeholder="工作区自动发现，或输入 HTTPS 快照地址"><button type="button">选择配置文件</button></fieldset></form>
 <div class="results">输入完整方法名或唯一的服务名和方法名。也可以从调用链或函数图直接反查。</div>`;
  document.body.append(panel);
  const input = panel.querySelector("input"),
    select = panel.querySelector("select"),
    body = panel.querySelector(".results"),
    submit = panel.querySelector("form button");
  const column = panel.querySelector("input[hidden]"),
    access = panel.querySelector("select[hidden]");
  const apolloFields = panel.querySelector(".apolloFields");
  const [namespace, localEnv] = apolloFields.querySelectorAll("input");
  const config = panel.querySelector(".redisFields"),
    [env, source] = config.querySelectorAll("input");
  config.querySelector("button").onclick = async () => {
    try {
      const file = await invoke("pick_config");
      if (file) source.value = file;
    } catch (e) {
      body.textContent = String(e);
    }
  };
  const close = () => {
    panel.close();
    panel.remove();
  };
  panel.querySelector("button").onclick = close;
  panel.oncancel = close;
  panel.onkeydown = (e) => e.stopPropagation();
  select.onchange = () => {
    const db = select.value === "table";
    column.hidden = !db;
    access.value = "";
    access.hidden = !db && !select.value.startsWith("redis");
    config.hidden = !select.value.startsWith("redis");
    config.disabled = config.hidden;
    apolloFields.hidden = select.value !== "apollo";
    if (!apolloFields.hidden) {
      body.textContent =
        "输入配置项或以 * 结尾的前缀，查看 HTTP 入口、gRPC、读取依据和关联数据库操作。仅分析本地文件。";
      input.placeholder = "例如 routing.*";
      input.value = "";
      input.focus();
      return;
    }
    if (select.value.startsWith("redis")) {
      const prefix = select.value === "redisPrefix";
      const byConfig = select.value === "redisConfig";
      body.textContent = byConfig
        ? "输入配置项名称，查看实际键、来源与 HTTP 调用路径。脱敏值只显示依赖。"
        : "区分大小写，前缀无需加 *。动态拼接的键标为候选，可按读写筛选。";
      input.placeholder = byConfig
        ? "例如 orders.cache.key"
        : prefix
          ? "例如 orders:"
          : "例如 orders:latest";
      input.value = "";
      input.focus();
      return;
    }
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
  select.value = initial.apollo
    ? "apollo"
    : initial.redisKey
      ? "redisKey"
      : initial.redisPrefix
        ? "redisPrefix"
        : initial.table
          ? "table"
          : initial.name
            ? "name"
            : "rpc";
  select.onchange();
  namespace.value = initial.namespace || "";
  localEnv.value = initial.env || "";
  input.value =
    initial.apollo ||
    initial.redisKey ||
    initial.redisPrefix ||
    initial.table ||
    initial.rpc ||
    initial.name ||
    "";
  panel.querySelector("form").onsubmit = async (e) => {
    e.preventDefault();
    const redis = select.value.startsWith("redis");
    const value = redis ? input.value : input.value.trim();
    if (!value || submit.disabled) return;
    const args =
      select.value === "name" && value === initial.name
        ? initial
        : { [select.value]: value };
    apolloFields.disabled = true;
    config.disabled = true;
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
          await (select.value === "apollo"
            ? invoke("apollo_callers", {
                key: value,
                namespace: namespace.value.trim(),
                env: localEnv.value.trim(),
              })
            : redis
              ? invoke("redis_callers", {
                  key: value,
                  mode: select.value,
                  env: env.value.trim(),
                  source: source.value.trim(),
                  access: access.value,
                })
              : select.value === "table"
                ? invoke("database_callers", {
                    table: value,
                    column: column.value.trim(),
                    access: access.value,
                  })
                : invoke("api_callers", args)),
        ),
        body,
        (item) => {
          const filter = access.value;
          select.value = "redisConfig";
          select.onchange();
          access.value = filter;
          input.value = item;
          panel.querySelector("form").requestSubmit();
        },
      );
    } catch (err) {
      body.textContent = String(err);
    } finally {
      apolloFields.disabled = false;
      config.disabled = config.hidden;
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
