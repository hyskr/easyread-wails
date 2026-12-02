const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { test } = require("node:test");

function render(blocks, options = {}) {
  const paperEl = { innerHTML: "" };
  const bodyClass = new Set();
  const PR = {
    t: (s, v) => v ? s.replace(/\{(\w+)\}/g, (m, k) => v[k]) : s,
    titleOf: (m) => m.title_en || "",
    state: {
      paper: { meta: { title_en: "Table test", pages: [{ n: 1, img: "pages/page-001.webp" }] }, translation: { done_pages: [1] }, blocks },
      reader: { edits: {} },
      discussion: { entries: [] },
      layout: {},
      item: {},
      job: {},
    },
    $: (sel) => sel === "#paper" ? paperEl : null,
    $$: () => [],
    esc: (s) => String(s == null ? "" : s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;"),
    md: (s) => String(s == null ? "" : s),
    plain: (s) => String(s == null ? "" : s),
    textFor: (key) => {
      const [id, field] = String(key).split("#");
      const b = blocks.find(x => x.id === id) || {};
      return field === "caption" ? (b.caption_zh || b.caption_en || "") : (b.zh || b.en || "");
    },
    agentText: (key) => PR.textFor(key),
    editOf: () => null,
    isEnKey: () => false,
    hasZh: (b) => !!(b && (b.zh || b.caption_zh)),
    blockKeys: (b) => b.type === "table" || b.type === "figure" ? [b.id + "#caption"] : [b.id],
    imageUrl: (rel) => rel,
    canAsk: () => false,
    store: { mode: "file" },
    usageShort: () => "",
    emit() {},
    on() {},
    fitWide() {},
    // These tests inspect generated markup; DOM reuse is a separate layer.
    updatePaperHtml: (element, html) => { element.innerHTML = html; },
  };
  if (options.references) PR.state.paper.references = options.references;
  if (options.pages) PR.state.paper.meta.pages = options.pages;
  if (options.job) PR.state.job = options.job;
  if (options.mode) PR.store.mode = options.mode;
  if (options.target) PR.state.paper.meta.target = options.target;
  if (options.edited) PR.state.reader.edits = {'f1#image': {zh: 'edited'}};
  PR.state.figure_images_enabled = options.figureImages === true;
  PR.pageCapHtml = () => "";
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, "../../easyread/web/js/common/markup.js"), "utf8"), { window: { PR }, URL });
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, "../../easyread/web/js/reader/render.js"), "utf8"), {
    window: { PR },
    document: {
      documentElement: { dataset: {} },
      body: { classList: { toggle() {} } },
      getElementById: () => null,
      createElement: () => ({ innerHTML: "", firstChild: null, classList: { contains: () => false, add() {} }, querySelector: () => null }),
    },
    console,
  });
  PR.renderPaper();
  return paperEl.innerHTML;
}

test("table body preserves nested row labels without indenting headings or numeric columns", () => {
  const block = {id: "t1", type: "table", page: 1, head: [["Label", "N"]],
    rows: [["排序", "N"], ["  按价格", "  10"], ["    升序", "8"], ["下一页", "3"]]};
  const html = render([block]);
  assert.match(html, /<td>排序<\/td>/);
  assert.ok(html.includes("<td>\u00a0\u00a0按价格</td>"));
  assert.ok(html.includes("<td>" + "\u00a0".repeat(4) + "升序</td>"));
  assert.match(html, /<td>下一页<\/td>/);
  assert.equal(block.rows[1][0], "  按价格");
  assert.ok(!html.includes("\u00a0\u00a010"));
});

test("translated figures pair original and translation without OCR text; stale results fall back", () => {
  const b = {id: 'f1', type: 'figure', page: 1, src: 'original.webp', image_en: 'Input', image_zh: '入力',
    translated_image: {src: 'translated.webp', source: 'original.webp', target: 'ja', image_en: 'Input', image_zh: '入力'}};
  const html = render([b], {target: 'ja'});
  assert.match(html, /data-translated-figure src="translated.webp"/);
  assert.match(html, /class="zh paired-translation figure-media"/);
  assert.match(html, /class="en figure-media"/);
  assert.doesNotMatch(html, /<details|data-key="f1#image"|入力|Input/);
  assert.match(html, /src="original.webp"/);
  assert.doesNotMatch(html, /class="figure-translation"/);
  for (const [block, options] of [[{...b, src: 'recropped.webp'}, {target: 'ja'}],
    [{...b, image_zh: 'new translation'}, {target: 'ja'}], [b, {target: 'de'}], [b, {target: 'ja', edited: true}]]) {
    const fallback = render([block], options);
    assert.doesNotMatch(fallback, /data-translated-figure/);
    assert.match(fallback, /figure-translation/);
  }
});

test('already translated documents offer image-only controls with progress and retries', () => {
  const block = {id: 'f1', type: 'figure', page: 1, src: 'original.webp'};
  const html = render([block], {mode: 'server', figureImages: true});
  assert.match(html, /data-t="figure-images"/);
  assert.match(html, /data-t="figure-image"/);
  assert.doesNotMatch(render([block]), /data-t="figure-image/);
  const running = render([block], {mode: 'server', figureImages: true, job: {type: 'figure-images', state: 'running', done: 1, total: 2, message: 'GENERATING'}});
  assert.match(running, /data-t="figure-image" disabled/);
  assert.match(running, /data-t="cancel-figure-images"/);
  assert.match(running, /GENERATING/);
  const failed = render([block], {mode: 'server', figureImages: true, job: {type: 'figure-images', state: 'partial', error: '<quota>', image_failed: {f1: 'quota'}}});
  assert.match(failed, /data-t="retry-figure-images"/);
  assert.match(failed, /&lt;quota&gt;/);
});

test('disabled image generation hides entry points while preserving existing image pairs', () => {
  const block = {id: 'f1', type: 'figure', page: 1, src: 'original.webp', image_en: 'Input', image_zh: '输入',
    translated_image: {src: 'translated.webp', source: 'original.webp', target: 'zh', image_en: 'Input', image_zh: '输入'}};
  const disabled = render([block], {mode: 'server', job: {type: 'figure-images', state: 'partial', image_failed: {f1: 'quota'}}});
  assert.doesNotMatch(disabled, /data-t="(?:figure-image|figure-images|retry-figure-images)"/);
  assert.match(disabled, /data-translated-figure src="translated.webp"/);
  assert.match(disabled, /class="en figure-media"/);
  assert.doesNotMatch(disabled, /<details|data-key="f1#image"/);
  const running = render([block], {mode: 'server', job: {type: 'figure-images', state: 'running'}});
  assert.match(running, /data-t="cancel-figure-images"/);
  assert.doesNotMatch(running, /data-t="figure-images"/);
});

test('regenerated images can use user-corrected labels without altering the translator text', () => {
  const b = {id: 'f1', type: 'figure', page: 1, src: 'original.webp', image_zh: 'old',
    translated_image: {src: 'corrected.webp', source: 'original.webp', target: 'zh', image_en: '', image_zh: 'edited'}};
  assert.match(render([b], {edited: true}), /data-translated-figure src="corrected.webp"/);
  assert.doesNotMatch(render([b]), /data-translated-figure/);
});

test("old single-cell notes render below the table while populated data rows stay inside", () => {
  const block = {id: "t1", type: "table", page: 1, head: [["A", "B"]],
    rows: [["Note: item", "21"], ["注：标准差。", ""], ["Notes: <source>"]]};
  const html = render([block]);
  assert.match(html, /<td>Note: item<\/td><td>21<\/td>/);
  assert.match(html, /<\/table>[\s\S]*注：标准差。[\s\S]*Notes: &lt;source&gt;/);
  assert.equal(block.rows.length, 3);
});

test("flat table head renders as one header row and does not hide later blocks", () => {
  const html = render([
    { id: "tab1", type: "table", page: 1, head: ["Method", "Score"], rows: [["A", "0.8"]] },
    { id: "p1", type: "para", page: 1, zh: "AFTER_TABLE" },
  ]);
  assert.match(html, /<thead><tr><th[^>]*>Method<\/th><th[^>]*>Score<\/th><\/tr><\/thead>/);
  assert.match(html, /AFTER_TABLE/);
});

test("one malformed block does not blank the rest of the reader", () => {
  const html = render([
    { id: "bad", type: "list", page: 1, items: "not-an-array" },
    { id: "p1", type: "para", page: 1, zh: "AFTER_MALFORMED_BLOCK" },
  ]);
  assert.match(html, /AFTER_MALFORMED_BLOCK/);
  assert.match(html, /bad/);
});

test("failed preparation shows escaped error and a model-free retry instead of a spinner", () => {
  const html = render([], { pages: [], mode: "server", job: { state: "error", error: 'MemoryError <script>bad()</script>' } });
  assert.match(html, /MemoryError &lt;script&gt;/);
  assert.match(html, /data-t="retry-prepare"/);
  assert.doesNotMatch(html, /class="spin"|<script>/);
  // main.js refreshes job-only updates only when this exact wrapper exists.
  assert.match(html, /class="pending-pages"><div class="pending"/);
});

test("only queued or running preparation shows a spinner", () => {
  for (const state of ["queued", "running", "cancelled", "done", ""]) {
    const html = render([], { pages: [], mode: "server", job: { state } });
    assert.equal(html.includes('class="spin"'), ["queued", "running"].includes(state));
    assert.equal(html.includes('data-t="retry-prepare"'), !["queued", "running"].includes(state));
  }
});

test("offline unprepared documents do not offer an unavailable retry API", () => {
  const html = render([], { pages: [], job: { state: "error", error: "MemoryError" } });
  assert.match(html, /MemoryError/);
  assert.doesNotMatch(html, /retry-prepare|class="spin"/);
});



test("references without a heading still get a jump destination", () => {
  const html = render([{id:'p1', type:'para', page:1, zh:'Text'}], {
    references:[{id:'7', text:'An extracted reference'}],
  });
  assert.match(html, /id="b-__references"/);
  assert.match(html, /id="ref-7"/);
});

test("translated table renders bilingual views cleanly and untranslated button only shows in server mode", () => {
  const translated = {
    id: "t-bi",
    type: "table",
    page: 1,
    caption_en: "Table 2.",
    caption_zh: "表 2。",
    head: [["Method", "Score"]],
    head_zh: [["方法", "得分"]],
    rows: [["Baseline", "80.0"]],
    rows_zh: [["基线", "80.0"]],
  };
  const biHtml = render([translated], { mode: "server" });
  assert.match(biHtml, /class="table-bilingual"/);
  assert.match(biHtml, /class="tbl-wrap zh paired-translation"/);
  assert.match(biHtml, /class="tbl-wrap en" lang="en"/);
  assert.match(biHtml, />方法<\/th>/);
  assert.match(biHtml, />Method<\/th>/);
  assert.doesNotMatch(biHtml, /data-t="translate-table"/);

  const untranslated = {
    id: "t-en",
    type: "table",
    page: 1,
    head: [["Method", "Score"]],
    rows: [["Baseline", "80.0"]],
  };
  const serverHtml = render([untranslated], { mode: "server" });
  // Default test stub has canAsk: () => false; offline mode also hides translate-table.
  assert.doesNotMatch(serverHtml, /data-t="translate-table"/);

  // Check with canAsk: () => true via direct vm execution.
  for (const [mode, blocks, wantBtn] of [
    ["server", [untranslated], true],
    ["file", [untranslated], false],
    ["server", [{ id: "t-num", type: "table", page: 1, head: [["1", "2"]], rows: [["3", "$x_1$"]] }], false],
  ]) {
    const paperEl = { innerHTML: "" };
    const PR = {
      t: (s) => s,
      titleOf: (m) => m.title_en || "",
      state: { paper: { meta: { title_en: "T", pages: [{ n: 1 }] }, translation: { done_pages: [1] }, blocks }, reader: { edits: {} }, discussion: { entries: [] }, layout: {}, item: {}, job: {} },
      $: (sel) => sel === "#paper" ? paperEl : null,
      $$: () => [],
      esc: (s) => String(s ?? ""),
      md: (s) => String(s ?? ""),
      plain: (s) => String(s ?? ""),
      imageUrl: (rel) => rel,
      canAsk: () => true,
      store: { mode },
      usageShort: () => "",
      emit() {},
      on() {},
      fitWide() {},
      updatePaperHtml: (el, h) => { el.innerHTML = h; },
      pageCapHtml: () => "",
    };
    vm.runInNewContext(fs.readFileSync(path.join(__dirname, "../../easyread/web/js/common/markup.js"), "utf8"), { window: { PR }, URL });
    vm.runInNewContext(fs.readFileSync(path.join(__dirname, "../../easyread/web/js/reader/render.js"), "utf8"), {
      window: { PR },
      document: { documentElement: { dataset: {} }, body: { classList: { toggle() {} } }, getElementById: () => null, createElement: () => ({ innerHTML: "", firstChild: null, classList: { contains: () => false, add() {} }, querySelector: () => null }) },
      console,
    });
    PR.renderPaper();
    assert.equal(paperEl.innerHTML.includes('data-t="translate-table"'), wantBtn);
    assert.equal(PR.tableParts(translated, "en").head[0][0], "Method");
    assert.equal(PR.tableParts(translated, "zh").head[0][0], "方法");
  }
});

test("continued tables join split cells across three pages and keep separate table numbers", () => {
  const t = (id, page, caption_en, rows) => ({id, page, caption_en, type:"table", head:[["Theory","Scope"]], rows});
  const blocks = [t("a", 1, "Table 1", [["Prospect","first"]]),
    t("b", 2, "Table 1 (continued)", [["Prospect (continued)",{en:"second",zh:"续文"}]]),
    t("c", 3, "**Table 1** (continued)", [["Prospect (continued)","third"],["Next","new"]]),
    t("d", 4, "Table 2 (continued)", [["Different","other"]])];
  const html = render(blocks);
  assert.equal((html.match(/<section class="blk blk-table"/g) || []).length, 2);
  assert.match(html, /first second third/);
  assert.match(html, /first 续文 third/);
  assert.doesNotMatch(html, /\[object Object\]/);
  for (const id of ["b","c"]) assert.equal(html.split('id="b-' + id + '"').length, 2);
});
