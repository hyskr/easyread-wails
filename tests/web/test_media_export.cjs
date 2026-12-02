const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { test } = require("node:test");

const readJs = (name) => fs.readFileSync(path.join(__dirname, "../../easyread/web/js/reader/" + name + ".js"), "utf8");

test("media-export routes table copies through Wails bridge and active/targeted language", async () => {
  const copiedTables = [];
  const clipboardWrites = [];
  const toasts = [];
  const PR = {
    t: (s) => s,
    plain: (s) => String(s ?? ""),
    esc: (s) => String(s ?? ""),
    toast: (m) => toasts.push(m),
    tableParts(b, lang) {
      return lang === "en"
        ? { head: b.head, rows: b.rows, notes: [] }
        : { head: b.head_zh || b.head, rows: b.rows_zh || b.rows, notes: [] };
    },
    openExportDialog() {},
  };
  const ctx = {
    window: {
      PR,
      easyreadDesktop: { copyTable: async (text) => { copiedTables.push(text); } },
    },
    document: { addEventListener() {} },
    navigator: { clipboard: { writeText: async (text) => { clipboardWrites.push(text); } } },
    Blob: class { constructor(parts, opts) { this.parts = parts; this.opts = opts; } },
  };
  vm.runInNewContext(readJs("media-export"), ctx);

  const block = {
    id: "t1",
    type: "table",
    num: "1",
    head: [["Model", "Formula"]],
    rows: [["Ours", "=SUM(A1:A2)"]],
    head_zh: [["模型", "公式"]],
    rows_zh: [["本文", "=SUM(A1:A2)"]],
  };
  const fakeHost = { querySelectorAll: () => [] };
  const enTarget = { closest: (sel) => (sel === ".tbl-wrap" ? { classList: { contains: (c) => c === "en" } } : null) };
  const zhTarget = { closest: (sel) => (sel === ".tbl-wrap" ? { classList: { contains: (c) => c === "zh" } } : null) };

  const enItems = PR.mediaExportItems(block, fakeHost, enTarget);
  const zhItems = PR.mediaExportItems(block, fakeHost, zhTarget);
  assert.equal(enItems.length, 2);
  await enItems[0].fn();
  await zhItems[0].fn();
  assert.deepEqual(copiedTables, ["Model\tFormula\r\nOurs\t'=SUM(A1:A2)", "模型\t公式\r\n本文\t'=SUM(A1:A2)"]);
  assert.equal(clipboardWrites.length, 0);
  assert.equal(toasts.length, 2);
});
