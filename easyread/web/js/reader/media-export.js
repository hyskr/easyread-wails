/* Copy the displayed figure, or the full table as spreadsheet cells. */
(function (PR) {
  "use strict";
  async function png(image) {
    await image.decode();
    const canvas = document.createElement("canvas");
    canvas.width = image.naturalWidth;
    canvas.height = image.naturalHeight;
    canvas.getContext("2d").drawImage(image, 0, 0);
    return new Promise((resolve, reject) => canvas.toBlob(blob => {
      if (blob) resolve(blob);
      else reject(new Error(PR.t("图片未能加载，请查看原页")));
    }, "image/png"));
  }

  async function blobToBase64(blob) {
    return new Promise((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(String(reader.result || "").split(",")[1] || "");
      reader.onerror = () => reject(reader.error || new Error(PR.t("无法复制图片")));
      reader.readAsDataURL(blob);
    });
  }

  async function copyFigureBlob(pngBlobPromise) {
    const blob = await pngBlobPromise;
    if (window.easyreadDesktop?.copyImage) {
      await window.easyreadDesktop.copyImage(await blobToBase64(blob));
      return;
    }
    if (!navigator.clipboard?.write || !window.ClipboardItem) {
      throw new Error(PR.t("当前环境不支持复制图片，可另存原图"));
    }
    await navigator.clipboard.write([new ClipboardItem({ "image/png": blob })]);
  }

  async function copyFigureImage(image) {
    return copyFigureBlob(png(image));
  }

  function tableText(block, lang) {
    const {head, rows} = PR.tableParts(block, lang);
    function cell(value) {
      const text = PR.plain ? PR.plain(String(value ?? "")).replace(/\u00a0/g, " ").replace(/[\t\r\n]+/g, " ") : String(value ?? "").replace(/\u00a0/g, " ").replace(/[\t\r\n]+/g, " ");
      // Spreadsheet apps may otherwise execute a formula copied from a paper.
      return /^\s*[=+@-]/.test(text) && !/^\s*[+-]?\d+(?:[.,Ee+-]\d+)*%?\s*$/.test(text) ? "'" + text : text;
    }
    return [...head, ...rows].map(row => row.map(cell).join("\t")).join("\r\n");
  }

  async function copyTable(block, lang) {
    const text = tableText(block, lang);
    if (window.easyreadDesktop?.copyTable) {
      await window.easyreadDesktop.copyTable(text);
      return;
    }
    await navigator.clipboard.writeText(text);
  }

  PR.mediaExport = { png, tableText, copyTable, copyFigureImage, copyFigureBlob };

  PR.mediaExportItems = function (block, host, target) {
    if (!host || !block || !["figure", "table"].includes(block.type)) return [];
    const figure = block.type === "figure";
    const image = target?.closest("img") || [...host.querySelectorAll(".figure-media img, .media-image img")]
      .find(img => img.getClientRects().length && !img.hidden);
    if (figure && !image) return [];
    const wrap = target?.closest?.(".tbl-wrap");
    const lang = wrap?.classList.contains("en") ? "en" : wrap?.classList.contains("zh") ? "zh" : undefined;
    const filename = (block.type + "-" + (block.num || block.id)).replace(/[^\w.-]+/g, "_") + (figure ? ".png" : ".tsv");
    const label = figure ? PR.t("保存图片") : PR.t("保存表格");
    return [
      {label: figure ? PR.t("复制图片") : PR.t("复制表格"), icon: "copy", fn: async () => {
        try {
          if (figure) await copyFigureImage(image);
          else await copyTable(block, lang);
          PR.toast(PR.t("已复制"));
        } catch (err) { PR.toast(err?.message ? PR.esc(err.message) : PR.t("复制失败，可用右键菜单保存文件")); }
      }},
      {label, icon: "download", fn: () => PR.openExportDialog({
        title: label, filename,
        prepare: () => figure ? png(image) : new Blob(["\ufeff", tableText(block, lang)], {type: "text/tab-separated-values;charset=utf-8"}),
      })},
    ];
  };

  document.addEventListener("contextmenu", event => {
    const preview = event.target.closest(".media-preview[data-media-block]");
    if (!preview || getSelection().toString()) return;
    const items = PR.mediaExportItems(PR.blockById[preview.dataset.mediaBlock], preview, event.target);
    if (!items.length) return;
    event.preventDefault();
    PR.menu({x: event.clientX, y: event.clientY}, items);
  });
})(window.PR);
