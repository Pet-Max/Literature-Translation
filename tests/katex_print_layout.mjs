import assert from "node:assert/strict";
import fs from "node:fs";
import vm from "node:vm";
import { pathToFileURL } from "node:url";

// 以可控的字形边界测量值驱动真实的打印前状态转换；实际 DOM 测量与分页另由浏览器测试覆盖。
export function checkInlineWrapBounds(report = () => {}) {
  const source = fs.readFileSync(new URL("../internal/render/assets/katex/render.js", import.meta.url), "utf8");
  let checks = 0;
  for (const columns of [1, 2]) {
    for (const [name, left, right, keepWrap] of [
      ["inside", 10, 90, true],
      ["at-tolerance", -2, 102, true],
      ["left-overflow", -5, 90, false],
      ["right-overflow", 10, 105, false],
      ["both-overflow", -5, 105, false],
    ]) {
      const classes = new Set(["ktx"]);
      const formula = {
        dataset: {}, style: {},
        classList: {
          add: x => classes.add(x), remove: x => classes.delete(x),
          contains: x => classes.has(x),
        },
        closest: () => null,
        querySelector: selector => selector === ".mord.text" ? {} : null,
      };
      const document = {
        addEventListener() {}, documentElement: { offsetHeight: 100 },
        querySelectorAll: selector => selector.startsWith(".doc-title .ktx") ? [formula] : [],
      };
      const ctx = vm.createContext({ window: {}, document, getComputedStyle: () => ({ fontSize: "15px", columnCount: String(columns) }) });
      vm.runInContext(source, ctx);
      ctx.getContainerBounds = () => ({ left: 0, right: 100, width: 100 });
      ctx.measureInlineInk = () => classes.has("ktx-wrap")
        ? { left, right, width: right - left }
        : { left: 0, right: 400, width: 400 };
      ctx.renderAll = ctx.fitWideFormulas = ctx.fitWideOverflow = () => {};
      ctx.promoteNarrowMathTables = () => 0;
      for (let pass = 0; pass < 3; pass++) {
        ctx.prepareForPrint();
        assert.equal(classes.has("ktx-wrap"), keepWrap, `${columns} columns ${name}, pass ${pass}`);
        assert.equal(parseFloat(formula.style.fontSize), keepWrap ? 13.2 : 6);
      }
      // 未切换为横向宽页的数学表格必须保留极小字号触发器，以触发后续宽表重排。
      formula.closest = selector => selector === "table.tbl-math:not(.lit-table-wide-page)" ? {} : null;
      ctx.prepareForPrint();
      assert.equal(classes.has("ktx-wrap"), false);
      assert.equal(parseFloat(formula.style.fontSize), 6);
      const label = `inline wrap ${columns} columns ${name}`;
      report(label, true);
      checks++;
    }
  }
  return checks;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const checks = checkInlineWrapBounds(name => console.log(`PASS ${name}`));
  console.log(`${checks} cases passed`);
}
