import { invoke } from "@tauri-apps/api/core";
import "./ai.css";

function add(parent, tag, text) {
  const el = document.createElement(tag);
  el.textContent = text;
  parent.append(el);
  return el;
}

function evidence(parent, ev) {
  const item = add(parent, "details", "");
  add(item, "summary", "#" + ev.ID + " · " + ev.Kind + "　" + ev.Site);
  add(item, "pre", ev.Text);
}
function recoveredQuery(parent, recovery) {
  const panel = add(parent, "div", "");
  panel.className = "lm-recovery";
  add(panel, "strong", "上下文还原 · " + recovery.Kind);
  add(panel, "p", recovery.Note);
  for (const path of recovery.Paths) {
    const group = add(panel, "details", "");
    add(group, "summary", "#" + path.Index + " · " + path.Guard);
    group.open = recovery.Paths.length === 1;
    add(group, "small", path.Site);
    add(group, "p", "涉及表　" + path.Tables.join("、"));
    for (const [label, values] of [
      ["字段与表达式", path.Columns],
      ["筛选候选和触发条件", path.Filters],
    ]) {
      if (!values?.length) continue;
      const fold = add(group, "details", "");
      add(fold, "summary", label + " · " + values.length);
      for (const value of values) add(fold, "div", value);
    }
    const query = add(group, "details", "");
    add(query, "summary", "查看还原 SQL 模板");
    add(query, "pre", path.SQL);
  }
}

function showResult(body, report) {
  const { Input, Answer, Cached } = report;
  body.replaceChildren();
  add(
    body,
    "small",
    [
      report.Provider,
      report.Model || "默认模型",
      !Answer ? "本地预览" : Cached ? "本地缓存" : "新分析",
      Input.Partial ? "上下文已截取" : "圈选证据",
      "仅核对引用编号，结论需复核",
    ].join(" · "),
  );
  if (!Answer) {
    add(body, "h3", "待发送 · " + Input.Evidence.length + " 条证据");
    add(body, "p", report.Endpoint);
    if (report.Question) add(body, "p", report.Question);
    for (const ev of Input.Evidence) evidence(body, ev);
  } else {
    add(body, "h3", Answer.Summary);
    Answer.Items.forEach((it, i) => {
      const block = add(body, "article", "");
      add(block, "b", String(i + 1).padStart(2, "0") + "　" + it.Title);
      add(block, "p", it.Detail);
      if (it.Recovery) {
        recoveredQuery(block, it.Recovery);
        const original = add(block, "details", "");
        add(original, "summary", "对照 AI 原始片段");
        add(original, "pre", it.SQL);
      } else if (it.SQL) add(block, "pre", it.SQL);
      if (it.Warning) add(block, "aside", it.Warning);
      for (const ref of it.Refs) evidence(block, Input.Evidence[ref - 1]);
    });
    if (Answer.Unknown) add(body, "aside", "待确认　" + Answer.Unknown);
  }
  body.scrollTop = 0;
}

export function openAI(target, originalSQL) {
  const dialog = document.createElement("dialog");
  dialog.className = "lm-ai";
  dialog.setAttribute("aria-label", "AI 分析");
  dialog.innerHTML = `<header><strong>AI 分析</strong><span></span><button data-close>关闭</button></header>
 <section><div><select aria-label="分析类型" data-mode>${target.number ? '<option value="sql">动态 SQL 解读</option>' : '<option value="flow">业务流程</option><option value="gaps">调用链缺口</option><option value="ask">源码问答</option><option value="impact">Git 变更影响</option>'}</select>
 <select aria-label="模型来源" data-provider><option value="codex">本机 Codex CLI</option><option value="openai">OpenAI 兼容 API</option></select>
 <input aria-label="模型" data-model placeholder="模型名（默认使用配置）"></div>
 <textarea rows="2" data-question aria-label="问题" placeholder="输入关于当前 API 的问题" hidden></textarea>
 <small data-note></small>
 </section>
 <div class="lm-answer" aria-live="polite"></div>
 <footer><label><input type="checkbox" data-refresh> 忽略缓存</label><button data-preview>预览证据</button><button class="primary" data-run disabled>确认发送并分析</button></footer>`;
  document.body.append(dialog);
  const q = (s) => dialog.querySelector(s);
  const body = q(".lm-answer"),
    mode = q("[data-mode]"),
    provider = q("[data-provider]"),
    model = q("[data-model]"),
    question = q("[data-question]"),
    run = q("[data-run]"),
    preview = q("[data-preview]");
  const inputs = [mode, provider, model, question];
  q("header span").textContent =
    target.method +
    " " +
    target.url +
    (target.number ? " · 路径 " + target.number : "");
  let check = "";
  function reset() {
    check = "";
    run.disabled = true;
    question.hidden = mode.value !== "ask";
    q("[data-note]").textContent =
      (provider.value === "codex"
        ? "本机 CLI 会将证据发给登录账户的模型服务。"
        : "使用 ~/.config/logicmap/ai.json 中的 BaseURL、Model、APIKey。") +
      "仅预览不会调用模型，请先检查敏感信息。";
    body.textContent = {
      flow: "归纳处理阶段、关键判断、跨服务调用与返回值。",
      gaps: "结合未解析调用点和候选路径，分析可能的实现与缺失证据。",
      ask: "结合当前 API 的本地调用图和源码片段回答问题。",
      sql: "分析所选原始调用路径的参数、可选条件与 SQL 模板。不会执行 SQL。",
      impact: "对比 HEAD 与工作区，检查当前 API 可达的已跟踪 Go 文件。",
    }[mode.value];
  }
  for (const input of inputs) input.oninput = reset;
  async function request(isPreview) {
    preview.disabled = run.disabled = true;
    for (const input of inputs) input.disabled = true;
    body.textContent = isPreview ? "正在本地圈选证据…" : "正在核对证据并分析…";
    try {
      const result = JSON.parse(
        await invoke("ai_analysis", {
          ...target,
          mode: mode.value,
          provider: provider.value,
          model: model.value.trim(),
          question: question.hidden ? "" : question.value.trim(),
          refresh: q("[data-refresh]").checked,
          check,
          preview: isPreview,
        }),
      );
      if (
        result.Input.Target !== target.method + " " + target.url ||
        (originalSQL &&
          !result.Input.Evidence.some(
            (e) => e.Kind === "SQL 模板" && e.Text === originalSQL,
          ))
      )
        throw Error("路径已变化或模板被脱敏，请刷新反查并核对当前路径。");
      check = isPreview ? result.Key : "";
      showResult(body, result);
    } catch (err) {
      check = "";
      body.textContent = String(err);
    } finally {
      preview.disabled = false;
      run.disabled = !check;
      for (const input of inputs) input.disabled = false;
    }
  }
  preview.onclick = () => request(true);
  run.onclick = () => request(false);
  q("[data-close]").onclick = () => dialog.close();
  dialog.onclose = () => dialog.remove();
  reset();
  dialog.showModal();
}
