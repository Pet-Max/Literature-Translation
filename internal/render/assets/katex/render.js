// render.js — 导出页的 KaTeX 挂载脚本（由 render.Build 以外链引用）。
// 抽成独立资源而非内联 <script>：导出页的 CSP 要求 script-src 'self'，
// 源 Markdown 里的原始 HTML 已被 goldmark 默认转义，双保险防脚本注入。
// 渲染完成（或失败）后置 __ktxDone，导出模块轮询后调用 prepareForPrint() 冻结打印布局。
window.__renderStats = { rendered: 0, errors: [], copyErrors: 0, strictWarnings: [] };
window.__printFrozen = false;

function isTransparentColor(c) {
  if (!c) { return false; }
  if (c === "transparent") { return true; }
  var m = c.match(/^rgba\(\s*[\d.]+\s*,\s*[\d.]+\s*,\s*[\d.]+\s*,\s*([\d.]+)\s*\)$/);
  return !!(m && parseFloat(m[1]) === 0);
}

var shiftedInkSelector = ".llap, .rlap, .clap, .cd-label-left, .cd-label-right, .mspace[style*='-'], [style*='margin-left:-'], [style*='margin-left: -'], [style*='margin-right:-'], [style*='margin-right: -'], [style*='left:-'], [style*='left: -']";

// measureVisibleInk 测量 .katex-html 中真实可见墨迹（文本 Range 与 SVG/横线）的左右极值，
// 补足 .llap/.rlap/.clap 及负间距等零宽定位子树超出布局盒的范围；
// 排除 MathML、不可见 \phantom（color:transparent）、空 strut/fix，并受内层 overflow:hidden/clip 裁剪约束。
function measureVisibleInk(visual, excludeTag) {
  var minL = Infinity, maxR = -Infinity;
  if (!visual || !visual.querySelector || !visual.querySelector(shiftedInkSelector)) {
    return { left: minL, right: maxR };
  }
  var range = document.createRange ? document.createRange() : null;
  function walk(node, clipL, clipR) {
    if (!node) { return; }
    if (node.nodeType === 3) {
      if (!range || !node.nodeValue || !node.nodeValue.trim()) { return; }
      range.selectNodeContents(node);
      var rects = range.getClientRects();
      for (var i = 0; i < rects.length; i++) {
        var r = rects[i];
        if (r.width <= 0 || r.height <= 0) { continue; }
        var l = Math.max(r.left, clipL);
        var ri = Math.min(r.right, clipR);
        if (ri > l) {
          if (l < minL) { minL = l; }
          if (ri > maxR) { maxR = ri; }
        }
      }
      return;
    }
    if (node.nodeType !== 1) { return; }
    var cl = node.classList;
    if (cl) {
      if (cl.contains("katex-mathml") || cl.contains("strut") || cl.contains("fix") || cl.contains("vlist-s")) {
        return;
      }
      if (excludeTag && cl.contains("tag")) { return; }
    }
    var cs = getComputedStyle(node);
    if (cs.display === "none" || cs.visibility === "hidden" || parseFloat(cs.opacity) === 0) {
      return;
    }
    var nextClipL = clipL, nextClipR = clipR;
    if (node !== visual && (cs.overflowX === "hidden" || cs.overflowX === "clip")) {
      var cr = node.getBoundingClientRect();
      nextClipL = Math.max(nextClipL, cr.left);
      nextClipR = Math.min(nextClipR, cr.right);
      if (nextClipR <= nextClipL) { return; }
    }
    var tag = node.tagName ? node.tagName.toUpperCase() : "";
    var transparentText = isTransparentColor(cs.color);
    if (tag === "SVG" || (cl && (cl.contains("frac-line") || cl.contains("overline-line") || cl.contains("underline-line") || cl.contains("rule")))) {
      var sr = node.getBoundingClientRect();
      if (sr.width > 0 && sr.height > 0) {
        var hasPaint = !transparentText || !isTransparentColor(cs.backgroundColor) || !isTransparentColor(cs.borderBottomColor) || !isTransparentColor(cs.borderTopColor);
        if (hasPaint) {
          var sl = Math.max(sr.left, nextClipL);
          var sri = Math.min(sr.right, nextClipR);
          if (sri > sl) {
            if (sl < minL) { minL = sl; }
            if (sri > maxR) { maxR = sri; }
          }
        }
      }
      if (tag === "SVG") { return; }
    }
    if (transparentText && tag !== "SVG") {
      // KaTeX \phantom 使用 color:transparent，跳过纯文本子节点但仍允许显式改色的后代
      for (var ci = 0; ci < node.childNodes.length; ci++) {
        if (node.childNodes[ci].nodeType === 1) {
          walk(node.childNodes[ci], nextClipL, nextClipR);
        }
      }
      return;
    }
    for (var k = 0; k < node.childNodes.length; k++) {
      walk(node.childNodes[k], nextClipL, nextClipR);
    }
  }
  walk(visual, -Infinity, Infinity);
  return { left: minL, right: maxR };
}

function measureInlineInk(el) {
  var vis = el.querySelector(".katex-html") || el;
  var r = vis.getBoundingClientRect();
  var left = r.left, right = r.right;
  var ink = measureVisibleInk(vis, false);
  if (Number.isFinite(ink.left)) { left = Math.min(left, ink.left); }
  if (Number.isFinite(ink.right)) { right = Math.max(right, ink.right); }
  return { left: left, right: right, width: Math.max(0, right - left) };
}

function measureDisplayGeometry(el) {
  var box = el.getBoundingClientRect();
  var visual = el.querySelector(".katex-html");
  if (!visual) {
    return {
      box: box,
      bodyLeft: NaN,
      bodyRight: NaN,
      tagLeft: NaN,
      leftAligned: el.classList.contains("ktx-disp-tag-left")
    };
  }
  var tagLeft = Infinity, bodyRight = -Infinity, bodyLeft = Infinity;
  Array.prototype.forEach.call(visual.children, function (node) {
    if (node.classList.contains("tag")) {
      var tr = node.getBoundingClientRect();
      if (tr.width > 0) { tagLeft = Math.min(tagLeft, tr.left); }
      return;
    }
    if (!node.classList.contains("base")) { return; }
    var r = node.getBoundingClientRect();
    if (r.width === 0 && r.height === 0) { return; }
    bodyRight = Math.max(bodyRight, r.right);
    bodyLeft = Math.min(bodyLeft, r.left);
  });
  var ink = measureVisibleInk(visual, true);
  if (Number.isFinite(ink.left)) { bodyLeft = Math.min(bodyLeft, ink.left); }
  if (Number.isFinite(ink.right)) { bodyRight = Math.max(bodyRight, ink.right); }
  return {
    box: box,
    bodyLeft: bodyLeft,
    bodyRight: bodyRight,
    tagLeft: tagLeft,
    leftAligned: el.classList.contains("ktx-disp-tag-left")
  };
}

// KaTeX tags are absolutely positioned: a formula can collide with its number
// without increasing scrollWidth. Only visible HTML nodes participate; never
// measure the hidden MathML accessibility copy.
function formulaOverflowPx(el) {
  var over = Math.max(0, el.scrollWidth - el.clientWidth);
  var g = measureDisplayGeometry(el);
  if (!Number.isFinite(g.bodyRight) || !Number.isFinite(g.bodyLeft)) {
    return Math.max(0, over);
  }
  var box = g.box;
  var bodyW = g.bodyRight - g.bodyLeft;
  if (g.leftAligned) {
    over = Math.max(over, g.bodyRight - box.right, box.left - g.bodyLeft);
    if (Number.isFinite(g.tagLeft)) {
      over = Math.max(over, g.bodyRight + 8 - g.tagLeft);
    }
  } else if (g.bodyLeft > box.left + 1) {
    // 真正居中时左右对称缩放，消除单侧碰撞需 2× 宽度缩减（调用方不再二次乘 2）
    over = Math.max(over, 2 * (g.bodyRight - box.right), 2 * (box.left - g.bodyLeft));
    if (Number.isFinite(g.tagLeft)) {
      over = Math.max(over, 2 * (g.bodyRight + 8 - g.tagLeft));
    }
  } else {
    // 已被溢出容器钳位在左缘时，实际超宽为 1×
    over = Math.max(over, bodyW - box.width, g.bodyRight - box.right, box.left - g.bodyLeft);
    if (Number.isFinite(g.tagLeft)) {
      over = Math.max(over, g.bodyRight + 8 - g.tagLeft);
    }
  }
  return Math.max(0, over);
}

// fitSingleDisplay 对单条行间公式执行「编号左对齐避让 → 精确比例缩放 → 逐轮复测」。
// 不使用 transform/zoom，避免 clientWidth/scrollWidth 与视觉宽度脱节。
function fitSingleDisplay(el, minFs, resetOnFail) {
  var base = parseFloat(el.dataset.baseFs) || parseFloat(getComputedStyle(el).fontSize) || 15;
  el.dataset.baseFs = base;
  var over = formulaOverflowPx(el);
  if (over <= 2) { return true; }
  var g = measureDisplayGeometry(el);
  if (Number.isFinite(g.tagLeft) && !el.classList.contains("ktx-disp-tag-left")) {
    var canLeftAlign = g.bodyLeft >= g.box.left - 1;
    el.classList.add("ktx-disp-tag-left");
    var nextOver = formulaOverflowPx(el);
    if (nextOver <= 2) { return true; }
    if (!canLeftAlign && nextOver >= over) {
      el.classList.remove("ktx-disp-tag-left");
    } else {
      over = nextOver;
    }
  }
  for (var i = 0; i < 12; i++) {
    over = formulaOverflowPx(el);
    if (over <= 2) { return true; }
    var cur = parseFloat(el.style.fontSize) || base;
    if (!resetOnFail && cur <= minFs + 0.01) { return false; }
    g = measureDisplayGeometry(el);
    var avail = el.clientWidth;
    if (g.leftAligned && Number.isFinite(g.tagLeft)) {
      var tagAvail = g.tagLeft - 8 - g.box.left;
      if (tagAvail > 24 && tagAvail < avail) { avail = tagAvail; }
    }
    if (avail <= 0) { return false; }
    var ratio = avail / (avail + over);
    if (ratio > 0.96) { ratio = 0.96; }
    var next = cur * ratio;
    if (resetOnFail) {
      if (next < minFs) {
        el.style.fontSize = "";
        el.classList.remove("ktx-disp-tag-left");
        return false;
      }
      el.style.fontSize = next + "px";
    } else {
      next = Math.max(minFs, next);
      el.style.fontSize = next + "px";
      if (next <= minFs) {
        return formulaOverflowPx(el) <= 2;
      }
    }
  }
  return formulaOverflowPx(el) <= 2;
}

function getColumnCount(contentEl) {
  if (!contentEl) { return 1; }
  var cc = parseInt(getComputedStyle(contentEl).columnCount, 10);
  return cc > 1 ? cc : 1;
}

function getColumnTrack(contentEl, el, ax) {
  var colCount = getColumnCount(contentEl);
  if (colCount <= 1 || (el.closest && el.closest(".ktx-span-all"))) {
    return null;
  }
  var clip = contentEl.getBoundingClientRect();
  var cs = getComputedStyle(contentEl);
  var gap = parseFloat(cs.columnGap) || 0;
  var padL = parseFloat(cs.paddingLeft) || 0;
  var padR = parseFloat(cs.paddingRight) || 0;
  var innerL = clip.left + padL;
  var innerW = clip.width - padL - padR;
  if (innerW <= 0) { return null; }
  var colW = (innerW - gap * (colCount - 1)) / colCount;
  var stride = colW + gap;
  var colIdx = Math.max(0, Math.min(colCount - 1, Math.floor((ax - innerL + gap * 0.25) / stride)));
  var colL = innerL + colIdx * stride;
  return { left: colL, right: colL + colW };
}

function pickFragmentRect(rects, ax, ay) {
  var exact = null;
  var band = null;
  var bandDist = Infinity;
  for (var i = 0; i < rects.length; i++) {
    var fr = rects[i];
    if (fr.width <= 0 || fr.height <= 0) { continue; }
    var inY = ay >= fr.top - 2 && ay <= fr.bottom + 2;
    if (inY && ax >= fr.left - 2 && ax <= fr.right + 2) {
      if (!exact || fr.width < exact.width) { exact = fr; }
      continue;
    }
    if (ay >= fr.top - 6 && ay <= fr.bottom + 6) {
      var clamped = Math.max(fr.left, Math.min(fr.right, ax));
      var dist = Math.abs(ax - clamped);
      if (fr.left <= ax + 4 && dist < bandDist) {
        bandDist = dist;
        band = fr;
      }
    }
  }
  return exact || band;
}

function getLandscapePageClip(rootEl) {
  var r = rootEl ? rootEl.getBoundingClientRect() : null;
  var cx = r && r.width > 0 ? (r.left + r.right) / 2 : window.innerWidth / 2;
  var w = 10.29 * 96;
  return { left: cx - w / 2, right: cx + w / 2, width: w };
}

// getContainerBounds 计算元素锚点所在栏片段、表格单元格内容区与根容器（封面标题或正文）的交集。
// 不要求整个溢出元素已落入片段内，避免溢出公式/宽表反而找不到所属栏。
function getContainerBounds(el) {
  var titleEl = el.closest ? el.closest(".doc-title") : null;
  var rootEl = titleEl || (el.closest ? el.closest(".content") : null) || document.querySelector(".content");
  if (!rootEl) { return null; }
  var clip = rootEl.getBoundingClientRect();
  if (!clip.width) { return null; }

  var visual = el.classList.contains("ktx") ? (el.querySelector(".katex-html") || el) : el;
  var vRects = visual.getClientRects ? visual.getClientRects() : [];
  var anchorRect = null;
  for (var i = 0; i < vRects.length; i++) {
    if (vRects[i].width > 0 && vRects[i].height > 0) { anchorRect = vRects[i]; break; }
  }
  if (!anchorRect) { anchorRect = visual.getBoundingClientRect(); }
  if (!anchorRect || (anchorRect.width === 0 && anchorRect.height === 0)) { return null; }

  var ax = anchorRect.left + Math.min(1, anchorRect.width * 0.5);
  var ay = anchorRect.top + Math.min(anchorRect.height * 0.5, 12);

  var wideTable = !titleEl && el.tagName !== "TABLE" && el.closest ? el.closest("table.lit-table-wide-page") : null;
  var baseBounds = wideTable ? getLandscapePageClip(rootEl) : clip;
  var left = baseBounds.left;
  var right = baseBounds.right;
  if (!titleEl && !wideTable) {
    var track = getColumnTrack(rootEl, el, ax);
    if (track) {
      left = Math.max(left, track.left);
      right = Math.min(right, track.right);
    }
  }
  var baseLeft = left, baseRight = right;

  var node = el.parentElement;
  while (node && node !== rootEl && node !== document.body && node !== wideTable) {
    var cs = getComputedStyle(node);
    var disp = cs.display;
    if (node.tagName === "TD" || node.tagName === "TH" ||
        disp === "block" || disp === "list-item" || disp === "flex" ||
        disp === "grid" || disp === "table-cell" || disp === "flow-root") {
      var fr = pickFragmentRect(node.getClientRects(), ax, ay);
      if (fr) {
        var padL = (parseFloat(cs.paddingLeft) || 0) + (parseFloat(cs.borderLeftWidth) || 0);
        var padR = (parseFloat(cs.paddingRight) || 0) + (parseFloat(cs.borderRightWidth) || 0);
        var nl = fr.left + padL;
        var nr = fr.right - padR;
        if (nr > nl + 8) {
          // 仅当片段本身不横跨整页双栏（例如未分片的联合盒）时收窄
          left = Math.max(left, nl);
          right = Math.min(right, nr);
        }
      }
    }
    node = node.parentElement;
  }
  if (right <= left + 8) {
    left = baseLeft;
    right = baseRight;
  }
  return { left: left, right: right, width: Math.max(0, right - left) };
}

// 先恢复自然布局。编号是绝对定位元素，不占表格的 min-content 宽度；
// 给可见层预留编号列（随字号缩放）及固定安全间隔。align 的多行编号
// 共用一个右对齐轨道，取整列最大宽度，不拼接不同公式行的坐标。
function resetMathTables() {
  var tables = [];
  document.querySelectorAll('.content table').forEach(function (t) {
    if (!t.querySelector('.ktx:not(.formula-error), .ktx-disp:not(.formula-error)')) { return; }
    tables.push(t);
    resetTableLayout(t);
    t.classList.add('tbl-math');
    t.querySelectorAll('.ktx, .ktx-disp').forEach(function (el) {
      el.style.fontSize = '';
      el.classList.remove('ktx-disp-tag-left', 'ktx-wrap');
      delete el.dataset.baseFs;
    });
    t.querySelectorAll('.ktx-disp .katex-html').forEach(function (v) { v.style.paddingRight = ''; });
  });
  var reserve = [];
  tables.forEach(function (t) {
    t.querySelectorAll('.ktx-disp .katex-html > .tag').forEach(function (tag) {
      var v = tag.parentElement;
      var fs = parseFloat(getComputedStyle(v).fontSize);
      var w = tag.getBoundingClientRect().width;
      if (fs > 0 && w > 0) { reserve.push([v, w / fs]); }
    });
    t.querySelectorAll('.ktx:not(.formula-error), .ktx-disp:not(.formula-error)').forEach(function (el) {
      el.dataset.naturalFs = getComputedStyle(el).fontSize;
    });
  });
  reserve.forEach(function (r) { r[0].style.paddingRight = 'calc(' + r[1] + 'em + 10px)'; });
}

function resetTableLayout(t) {
  t.classList.remove('tbl-fit', 'tbl-compact', 'tbl-dense', 'tbl-wrap');
  t.style.tableLayout = '';
  t.style.width = '';
  t.style.maxWidth = '';
  t.style.marginLeft = '';
  t.style.marginRight = '';
  var tracks = t.querySelector(':scope > colgroup[data-lit-fit]');
  if (tracks) { tracks.remove(); }
}

// 在允许单词拆行之前测量。否则长公式会把相邻的短编号压成逐字竖排，
// 此时即使表格外框未越界，测得的列宽也已经丢失了原始文字宽度。
function mathTrackBudget(t, available) {
  if (!t.rows.length || t.querySelector('colgroup, [colspan], [rowspan]')) { return; }
  var cells = t.rows[0].cells, n = cells.length;
  if (!n || n > 64 || available < n * 18) { return; }
  var cap = Math.min(8.5 * parseFloat(getComputedStyle(t).fontSize), available / n * 0.7);
  var widths = Array.from(cells, function (c) { return c.getBoundingClientRect().width + 1; });
  var floor = widths.map(function (w) { return Math.min(w, cap); });
  return { cells: cells, widths: widths, floor: floor, available: available };
}

function setMathTracks(t, budget) {
  var widths = budget.widths, floor = budget.floor, available = budget.available;
  var sum = function (a) { return a.reduce(function (x, y) { return x + y; }, 0); };
  var rem = available - sum(floor), need = sum(widths) - sum(floor);
  if (!(need > 0 && rem > 0)) { return; }
  var group = document.createElement('colgroup');
  group.dataset.litFit = '1';
  widths.forEach(function (w, i) {
    var col = document.createElement('col');
    col.style.width = ((floor[i] + (w - floor[i]) * rem / need) / available * 100) + '%';
    group.appendChild(col);
  });
  t.insertBefore(group, t.firstChild);
}

// fitWideFormulas — 行间公式宽度自适应：超宽者先编号避让再缩字号，其余不动。
// 每轮先把字号与左对齐类复位到自然值再测，多次调用不累积。
function fitWideFormulas() {
  resetMathTables();
  var list = Array.prototype.slice.call(document.querySelectorAll(".ktx-disp:not(.formula-error)"));
  if (!list.length) { return; }
  list.forEach(function (el) {
    if (!el.dataset.baseFs) {
      el.dataset.baseFs = parseFloat(getComputedStyle(el).fontSize) || 15;
    }
    el.style.fontSize = "";
    el.classList.remove("ktx-disp-tag-left");
  });
  list.forEach(function (el) {
    var base = parseFloat(el.dataset.baseFs) || 15;
    if (!el.closest('table')) { fitSingleDisplay(el, Math.max(6, base * 0.55), true); }
  });
}

// fitWideOverflow — 打印横向溢出收口：表格（按所在栏片段）与代码块逐级适配。
function fitWideOverflow() {
  var contents = document.querySelectorAll(".content");
  if (!contents.length) { return; }
  contents.forEach(function (contentEl) {
  var clip = contentEl.getBoundingClientRect();
  if (!clip.width) { return; }
  contentEl.querySelectorAll("table").forEach(function (t) {
    resetTableLayout(t);
    var math = t.classList.contains('tbl-math');
    function fits() {
      var bounds = getContainerBounds(t) || clip;
      var r = t.getBoundingClientRect();
      return r.right <= bounds.right + 1 && r.left >= bounds.left - 1;
    }
      if (math && t.classList.contains('lit-table-wide-page')) {
        // 命名横页使用纸张可用宽度，固定轨道并给短标记保留自然宽度，
        // 允许表格超出正文的纵页 max-width。
        var wideBudget = mathTrackBudget(t, 10.23 * 96 - 4);
        t.classList.add('tbl-wrap');
        t.style.tableLayout = 'fixed';
        t.style.width = '10.23in';
        t.style.maxWidth = 'none';
        // 表格以正文栏为基准对称越出，落在横页页边距之内。引用块、列表等容器的缩进
        // 必须实测后扣除；不能用表格自身的 em 推算（表格字号随容器变），否则偏出页边距被裁。
        t.style.marginLeft = '0px';
        t.style.marginRight = '0px';
        var indent = t.getBoundingClientRect().left - clip.left;
        var slack = (clip.width - 10.23 * 96) / 2;
        t.style.marginLeft = (slack - indent) + 'px';
        t.style.marginRight = '0';
        if (wideBudget) { setMathTracks(t, wideBudget); }
        return;
      }
    if (fits()) { return; }
    if (math) {
      // 先缩小留白，再允许长单词拆行；避免仅因大表头而缩小整表。
      t.classList.add('tbl-compact');
      if (fits()) { return; }
      t.classList.add('tbl-dense');
      if (fits()) { return; }
      var available = (getContainerBounds(t) || clip).width - 4;
      var budget = mathTrackBudget(t, available);
      t.classList.add('tbl-wrap');
      if (fits() && (!budget || budget.floor.every(function (w, i) {
        return budget.cells[i].getBoundingClientRect().width + 1 >= w;
      }))) { return; }
      t.classList.remove('tbl-wrap');
    }
    t.classList.add('tbl-fit');
    if (fits()) { return; }
    if (math) {
      budget = mathTrackBudget(t, available);
      if (budget) { setMathTracks(t, budget); }
      t.classList.add('tbl-wrap');
      if (!budget && fits()) { return; }
    }
    t.style.tableLayout = 'fixed';
    t.style.width = 'calc(100% - 4px)';
  });
  if (!window.__printFrozen) {
    contentEl.querySelectorAll('table .ktx-disp:not(.formula-error)').forEach(function (el) {
      var base = parseFloat(getComputedStyle(el).fontSize);
      el.dataset.baseFs = base;
      fitSingleDisplay(el, Math.max(6, base * 0.55), true);
    });
  }
  // 超宽代码块先按比例缩容至 8.5px；若单行过长仍溢出，则限定字号并回退软折行以防截断内容。
  contentEl.querySelectorAll("pre").forEach(function (p) {
    p.style.fontSize = "";
    p.style.whiteSpace = "";
    p.style.overflowWrap = "";
    if (p.scrollWidth <= p.clientWidth + 2) { return; }
    var base = parseFloat(getComputedStyle(p).fontSize) || 14;
    for (var i = 0; i < 8 && p.scrollWidth > p.clientWidth + 2; i++) {
      var cur = parseFloat(getComputedStyle(p).fontSize) || base;
      var next = Math.max(8.5, cur * p.clientWidth / p.scrollWidth);
      p.style.fontSize = next + "px";
      if (next <= 8.51) { break; }
    }
    if (p.scrollWidth > p.clientWidth + 2) {
      p.style.fontSize = Math.min(base, 11.5) + "px";
      p.style.whiteSpace = "pre-wrap";
      p.style.overflowWrap = "anywhere";
    }
  });
  });
}

function isMeaningfulNode(node) {
  if (node.nodeType === 1) { return true; }
  if (node.nodeType === 3) { return node.textContent.trim() !== ""; }
  return false;
}

function isIsolatedDisplayP(p) {
  if (!p || p.tagName !== "P") { return false; }
  var hasDisp = false;
  for (var i = 0; i < p.childNodes.length; i++) {
    var ch = p.childNodes[i];
    if (ch.nodeType === 3) {
      if (ch.textContent.trim() !== "") { return false; }
    } else if (ch.nodeType === 1 && ch.classList.contains("ktx-disp")) {
      hasDisp = true;
    } else {
      return false;
    }
  }
  return hasDisp;
}

// promoteDisplayToSpanAll 在双栏打印中把超栏独立行间公式安全提升为全宽（column-span: all），
// 并返回实际被提升的容器节点供调用方清理同容器内兄弟公式的残留缩号。
function promoteDisplayToSpanAll(contentEl, el) {
  if (!contentEl || el.closest(".ktx-span-all, table, ul, ol, li, .toc")) {
    return null;
  }
  var parent = el.parentElement;
  if (parent === contentEl) {
    el.classList.add("ktx-span-all");
    return el;
  }
  if (!isIsolatedDisplayP(parent)) {
    return null;
  }
  if (parent.parentElement === contentEl) {
    parent.classList.add("ktx-span-all");
    return parent;
  }
  var bq = parent.parentElement;
  if (bq && bq.tagName === "BLOCKQUOTE" && bq.parentElement === contentEl) {
    var meaningful = [];
    for (var i = 0; i < bq.childNodes.length; i++) {
      if (isMeaningfulNode(bq.childNodes[i])) {
        meaningful.push(bq.childNodes[i]);
      }
    }
    var onlyDisplays = meaningful.length > 0 && meaningful.every(function (n) {
      return n.nodeType === 1 && (n.classList.contains("ktx-disp") || isIsolatedDisplayP(n));
    });
    if (onlyDisplays) {
      bq.classList.add("ktx-span-all");
      return bq;
    }
    var before = [], after = [], seen = false;
    while (bq.firstChild) {
      var child = bq.removeChild(bq.firstChild);
      if (child === parent) {
        seen = true;
        continue;
      }
      if (!seen) { before.push(child); } else { after.push(child); }
    }
    var frag = document.createDocumentFragment();
    if (before.some(isMeaningfulNode)) {
      var bqBefore = bq.cloneNode(false);
      bqBefore.classList.add("ktx-bq-split");
      before.forEach(function (n) { bqBefore.appendChild(n); });
      frag.appendChild(bqBefore);
    }
    var bqMid = bq.cloneNode(false);
    bqMid.classList.add("ktx-span-all", "ktx-bq-split");
    bqMid.appendChild(parent);
    frag.appendChild(bqMid);
    if (after.some(isMeaningfulNode)) {
      var bqAfter = bq.cloneNode(false);
      bqAfter.classList.add("ktx-bq-split");
      after.forEach(function (n) { bqAfter.appendChild(n); });
      frag.appendChild(bqAfter);
    }
    contentEl.insertBefore(frag, bq);
    contentEl.removeChild(bq);
    return bqMid;
  }
  return null;
}

// fitPrintFormulas — 打印期第二阶段公式适配（只在导出打印通道调用，
// 屏幕预览不调用）：双栏超宽独立公式先安全跨栏，仍越界者按比例缩至最小 6px；
// 行内公式按所在容器（封面标题或栏片段与单元格）边界单条缩放（最小 6px）。
function fitPrintFormulas() {
  document.querySelectorAll(".content").forEach(function (contentEl) {
    var clip = contentEl.getBoundingClientRect();
    var colCount = clip.width ? getColumnCount(contentEl) : 1;
    var anyPromoted = false;
    if (colCount > 1) {
      var candidates = Array.prototype.slice.call(contentEl.querySelectorAll(".ktx-disp:not(.formula-error)"));
      candidates.forEach(function (el) {
        if (formulaOverflowPx(el) <= 2) { return; }
        var promoted = promoteDisplayToSpanAll(contentEl, el);
        if (!promoted) { return; }
        var affected = promoted.classList && promoted.classList.contains("ktx-disp")
          ? [promoted]
          : Array.prototype.slice.call(promoted.querySelectorAll(".ktx-disp:not(.formula-error)"));
        affected.forEach(function (d) {
          d.style.fontSize = "";
          d.classList.remove("ktx-disp-tag-left");
        });
        anyPromoted = true;
      });
    }
    // 跨栏提升若改变了表格所在栏，须在行内公式测量前完成最终缩表，防止表内公式漏缩
    if (anyPromoted) {
      fitWideOverflow();
    }
  });

  document.querySelectorAll(".ktx-disp:not(.formula-error)").forEach(function (el) {
    if (el.closest('table')) { el.dataset.baseFs = getComputedStyle(el).fontSize; }
    if (formulaOverflowPx(el) > 2) {
      fitSingleDisplay(el, 6, false);
    }
  });

  var inlines = Array.prototype.slice.call(document.querySelectorAll(".doc-title .ktx:not(.formula-error), .content .ktx:not(.formula-error)"));
  var baseSizes = inlines.map(function (el) {
    if (!el.dataset.baseFs) {
      el.dataset.baseFs = parseFloat(getComputedStyle(el).fontSize) || 15;
    }
    return parseFloat(el.dataset.baseFs) || 15;
  });
  inlines.forEach(function (el) { el.style.fontSize = ""; el.classList.remove("ktx-wrap"); });
  inlines.forEach(function (el, idx) {
    var base = baseSizes[idx];
    for (var i = 0; i < 10; i++) {
      var bounds = getContainerBounds(el);
      if (!bounds || bounds.width <= 0) { return; }
      var ink = measureInlineInk(el);
      var leftOver = bounds.left - ink.left;
      var rightOver = ink.right - bounds.right;
      var over = Math.max(leftOver, rightOver);
      if (ink.width <= 0 || over <= 1) { return; }
      var cur = parseFloat(el.style.fontSize) || base;
      if (cur <= 6.01) { break; }
      var target = ink.width > bounds.width ? bounds.width : Math.max(12, ink.width - over);
      var ratio = Math.min(0.92, target / ink.width);
      if (ink.width <= bounds.width && ratio < 0.72) { ratio = 0.72; }
      var next = Math.max(6, cur * ratio);
      el.style.fontSize = next + "px";
      if (next <= 6) { break; }
    }
    // 若极长行内公式（例如内嵌整句 \text{...}）缩至最小字号 6px 仍越界，仅对含 .mord.text 的文本混排公式放开软折行；
    // 未晋升横页的表格内数学单元格禁用软折行，保留 6px 供 promoteNarrowMathTables 触发横页晋升；
    // 折行后仍越界或纯符号公式越界时还原字号，越界由 ContentGate 报告。
    var finalBounds = getContainerBounds(el);
    var inUnpromotedMathTable = !!(el.closest && el.closest("table.tbl-math:not(.lit-table-wide-page)"));
    if (!inUnpromotedMathTable && finalBounds && finalBounds.width > 0 && el.querySelector(".mord.text")) {
      var finalInk = measureInlineInk(el);
      if (finalInk.width > 0 && Math.max(finalBounds.left - finalInk.left, finalInk.right - finalBounds.right) > 2) {
        var prevFs = el.style.fontSize;
        el.classList.add("ktx-wrap");
        el.style.fontSize = Math.min(base, Math.max(9.5, base * 0.88)) + "px";
        var wrappedInk = measureInlineInk(el);
        var wrappedBounds = getContainerBounds(el);
        if (wrappedBounds && wrappedBounds.width > 0 && wrappedInk.width > 0 &&
            Math.max(wrappedBounds.left - wrappedInk.left, wrappedInk.right - wrappedBounds.right) > 2) {
          el.classList.remove("ktx-wrap");
          el.style.fontSize = prevFs;
        }
      }
    }
  });
}

// 在双栏模式下把命名横页表格及其引导标题/引用块拆到独立单栏 .lit-wide-host 中，
// 避免 Chromium 多栏容器在 column-span: all 之后吞掉 break-after: page。
function isolateWideTableFromColumns(t) {
  var content = t && t.closest ? t.closest('.content') : null;
  if (!content || content.classList.contains('lit-wide-host') || getColumnCount(content) <= 1) { return; }
  var topNode = t;
  while (topNode && topNode.parentElement !== content) {
    topNode = topNode.parentElement;
  }
  if (!topNode) { return; }
  var parent = content.parentElement;
  if (!parent) { return; }

  // 若表是 direct-child blockquote 的直接子元素，且容器内还有前后非引导内容，只把引导与表格拆分出来；
  // 若表嵌套在更深层容器（如引用块内的列表或嵌套引用块）内，则整体隔离 topNode，避免误留空引用块。
  var midNode = topNode;
  var trailingInside = null;
  if (topNode !== t && topNode.tagName === 'BLOCKQUOTE' && t.parentElement === topNode) {
    var startEl = t;
    while (startEl.previousElementSibling && startEl.previousElementSibling.classList.contains('lit-table-wide-intro')) {
      startEl = startEl.previousElementSibling;
    }
    var before = [], mid = [], after = [], phase = 0;
    while (topNode.firstChild) {
      var ch = topNode.removeChild(topNode.firstChild);
      if (phase === 0 && ch === startEl) { phase = 1; }
      if (phase === 0) { before.push(ch); }
      else if (phase === 1) {
        mid.push(ch);
        if (ch === t) { phase = 2; }
      } else { after.push(ch); }
    }
    if (before.some(isMeaningfulNode)) {
      topNode.classList.remove('lit-table-wide-quote');
      before.forEach(function (n) { topNode.appendChild(n); });
      var bqMid = topNode.cloneNode(false);
      bqMid.classList.add('lit-table-wide-quote');
      mid.forEach(function (n) { bqMid.appendChild(n); });
      midNode = bqMid;
    } else {
      before.forEach(function (n) { topNode.appendChild(n); });
      mid.forEach(function (n) { topNode.appendChild(n); });
    }
    if (after.some(isMeaningfulNode)) {
      trailingInside = topNode.cloneNode(false);
      trailingInside.classList.remove('lit-table-wide-quote');
      after.forEach(function (n) { trailingInside.appendChild(n); });
    }
  }

  var afterNodes = [];
  if (trailingInside) { afterNodes.push(trailingInside); }
  var cur = topNode.nextSibling;
  while (cur) {
    var nxt = cur.nextSibling;
    content.removeChild(cur);
    afterNodes.push(cur);
    cur = nxt;
  }

  var bandNodes = [];
  if (midNode === topNode) {
    var sib = topNode.previousElementSibling;
    var intros = [];
    while (sib && sib.classList.contains('lit-table-wide-intro')) {
      intros.unshift(sib);
      sib = sib.previousElementSibling;
    }
    intros.forEach(function (n) { content.removeChild(n); bandNodes.push(n); });
    if (midNode.parentElement === content) { content.removeChild(midNode); }
  }
  bandNodes.push(midNode);

  var refNext = content.nextSibling;
  var wideHost = content.cloneNode(false);
  wideHost.classList.add('lit-wide-host');
  bandNodes.forEach(function (n) { wideHost.appendChild(n); });
  parent.insertBefore(wideHost, refNext);

  if (afterNodes.some(isMeaningfulNode)) {
    var tailHost = content.cloneNode(false);
    afterNodes.forEach(function (n) { tailHost.appendChild(n); });
    parent.insertBefore(tailHost, wideHost.nextSibling);
  }
  var hasBefore = false;
  for (var k = 0; k < content.childNodes.length; k++) {
    if (isMeaningfulNode(content.childNodes[k])) { hasBefore = true; break; }
  }
  if (!hasBefore && content.parentElement === parent) {
    parent.removeChild(content);
  }
}

// 表格内公式在竖页中被压到不可读字号时，给整张表申请命名横页。
// 只根据已经完成字体加载、且有自然字号记录的公式做判断；尺寸未知继续走原有告警，
// 避免因缺字体或异步布局把普通表格误切成横页。类名一旦加上就保留，保证重复打印准备稳定。
function promoteNarrowMathTables() {
  var newlyPromoted = 0;
  document.querySelectorAll('.content table.tbl-math').forEach(function (t) {
    if (t.classList.contains('lit-table-wide-page')) { return; }
    var needs = false;
    t.querySelectorAll('.ktx:not(.formula-error), .ktx-disp:not(.formula-error)').forEach(function (el) {
      var base = parseFloat(el.dataset.naturalFs);
      var fs = parseFloat(getComputedStyle(el).fontSize);
      var visual = el.querySelector('.katex-html');
      if (base > 0 && fs > 0 && visual && visual.getClientRects().length &&
          (fs < base * 0.70 || fs < 8)) {
        needs = true;
      }
    });
    if (!needs) { return; }
    t.classList.add('lit-table-wide-page');
    newlyPromoted++;
    // 表格分段计划会将紧邻的连续标题、显式表注与表格作为一个语义单元。
    // 一起切到命名页，避免标题或表注留在上一张纵页。
    var intro = t.previousElementSibling;
    if (intro && intro.classList.contains('lit-keep-next')) {
      intro.classList.add('lit-table-wide-intro');
      intro = intro.previousElementSibling;
    }
    while (intro && /^H[1-6]$/.test(intro.tagName)) {
      intro.classList.add('lit-table-wide-intro');
      intro = intro.previousElementSibling;
    }
    var ancestor = t.parentElement;
    var content = t.closest ? t.closest('.content') : document.querySelector('.content');
    while (ancestor && ancestor !== content) {
      if (ancestor.tagName === 'BLOCKQUOTE') { ancestor.classList.add('lit-table-wide-quote'); }
      ancestor = ancestor.parentElement;
    }
    isolateWideTableFromColumns(t);
  });
  return newlyPromoted;
}

// prepareForPrint 统一打印准备入口：冻结后续异步回调，完成渲染并迭代收敛横页宽表与公式适配。
function prepareForPrint() {
  window.__printFrozen = true;
  renderAll();
  for (var pass = 0; pass < 8; pass++) {
    fitWideFormulas();
    fitWideOverflow();
    fitPrintFormulas();
    if (promoteNarrowMathTables() === 0) {
      break;
    }
    // 命名页及分栏隔离改变打印分页上下文，强制同步布局后重测直至不再有新表晋升。
    void document.documentElement.offsetHeight;
  }
  return true;
}

// collectRenderReport 汇总渲染计数、分段编号计数（HTML 与 MathML 独立统计，含封面标题与正文，不含 TOC 副本）及左右真实墨迹溢出诊断。
function collectRenderReport() {
  var st = window.__renderStats;
  if (!st) { throw new Error("缺少公式渲染统计"); }
  var dispList = Array.prototype.slice.call(document.querySelectorAll(".ktx-disp:not(.formula-error)"));
  var overflow = [];
  dispList.forEach(function (e, idx) {
    var over = formulaOverflowPx(e);
    if (over > 2) {
      var fs = parseFloat(getComputedStyle(e).fontSize) || 0;
      var tex = (e.getAttribute("data-tex") || "").replace(/\s+/g, " ").trim().slice(0, 80);
      overflow.push("#" + (idx + 1) + " cw=" + Math.round(e.clientWidth) + "px fs=" + fs.toFixed(1) + "px over=" + over.toFixed(1) + "px " + tex);
    }
  });
  var inlineOverflow = [];
  var inlineOverflowCount = 0;
  var inlinePageOverflow = [];
  var inlinePageOverflowCount = 0;
  var contentEl = document.querySelector(".content");
  var titleEl = document.querySelector(".doc-title");
  var contentClip = contentEl ? contentEl.getBoundingClientRect() : null;
  var titleClip = titleEl ? titleEl.getBoundingClientRect() : null;
  var rootClipEl = document.body || document.documentElement;
  var docClip = rootClipEl ? rootClipEl.getBoundingClientRect() : null;
  var inlList = Array.prototype.slice.call(document.querySelectorAll(".doc-title .ktx:not(.formula-error), .content .ktx:not(.formula-error)"));
  inlList.forEach(function (e, idx) {
    var b = getContainerBounds(e);
    if (!b || b.width <= 0) { return; }
    var ink = measureInlineInk(e);
    if (ink.width <= 0) { return; }
    var leftOver = b.left - ink.left;
    var rightOver = ink.right - b.right;
    var over = Math.max(leftOver, rightOver);
    if (over > 2) {
      var side = leftOver >= rightOver ? "L" : "R";
      inlineOverflowCount++;
      var fs = parseFloat(getComputedStyle(e).fontSize) || 0;
      var tex = (e.getAttribute("data-tex") || "").replace(/\s+/g, " ").trim().slice(0, 80);
      var entry = "#" + (idx + 1) + " side=" + side + " cw=" + Math.round(b.width) + "px fs=" + fs.toFixed(1) + "px over=" + over.toFixed(1) + "px " + tex;
      if (inlineOverflow.length < 5) { inlineOverflow.push(entry); }
    }
    var inTitle = !!(e.closest && e.closest(".doc-title"));
    var ownerContent = !inTitle && e.closest ? e.closest(".content") : contentEl;
    var ownerClip = ownerContent ? ownerContent.getBoundingClientRect() : contentClip;
    var inWideTable = !inTitle && !!(e.closest && e.closest("table.lit-table-wide-page"));
    var pageClip = inTitle ? (titleClip && titleClip.width > 0 ? titleClip : docClip)
      : (inWideTable ? getLandscapePageClip(ownerContent) : (ownerClip && ownerClip.width > 0 ? ownerClip : docClip));
    if (!inWideTable && pageClip && docClip && docClip.width > 0) {
      var clipL = Math.max(pageClip.left, docClip.left);
      var clipR = Math.min(pageClip.right, docClip.right);
      if (clipR > clipL) {
        pageClip = { left: clipL, right: clipR, width: clipR - clipL };
      }
    }
    if (pageClip && pageClip.width > 0) {
      var pLeftOver = pageClip.left - ink.left;
      var pRightOver = ink.right - pageClip.right;
      var pOver = Math.max(pLeftOver, pRightOver);
      if (pOver > 2) {
        var pSide = pLeftOver >= pRightOver ? "L" : "R";
        inlinePageOverflowCount++;
        if (inlinePageOverflow.length < 5) {
          var pfs = parseFloat(getComputedStyle(e).fontSize) || 0;
          var ptex = (e.getAttribute("data-tex") || "").replace(/\s+/g, " ").trim().slice(0, 80);
          inlinePageOverflow.push("inline#" + (idx + 1) + " side=" + pSide + " fs=" + pfs.toFixed(1) + "px over=" + pOver.toFixed(1) + "px " + ptex);
        }
      }
    }
  });
  document.querySelectorAll(".content table.lit-table-wide-page").forEach(function (wt, wIdx) {
    var owner = (wt.closest && wt.closest(".content")) || contentEl;
    var landClip = owner ? getLandscapePageClip(owner) : null;
    if (!landClip || !(landClip.width > 0)) { return; }
    var tr = wt.getBoundingClientRect();
    var tOver = Math.max(landClip.left - tr.left, tr.right - landClip.right);
    if (tOver > 2) {
      inlinePageOverflowCount++;
      if (inlinePageOverflow.length < 5) {
        inlinePageOverflow.push("wide-table#" + (wIdx + 1) + " over=" + tOver.toFixed(1) + "px");
      }
    }
  });
  // Count source formula containers, not KaTeX rows, script glyphs or tags.
  var tableMath = { small: 0, unknown: 0 };
  document.querySelectorAll('.content table .ktx:not(.formula-error), .content table .ktx-disp:not(.formula-error)').forEach(function (el) {
    var base = parseFloat(el.dataset.naturalFs);
    var fs = parseFloat(getComputedStyle(el).fontSize);
    var visual = el.querySelector('.katex-html');
    if (!(base > 0 && fs > 0) || !visual || !visual.getClientRects().length || (document.fonts && document.fonts.status !== 'loaded')) {
      tableMath.unknown++;
    } else if (fs < base * 0.70 || fs < 8) {
      tableMath.small++;
    }
  });
  return {
    tableMath: tableMath,
    tableLandscape: document.querySelectorAll('.content table.lit-table-wide-page').length,
    katexLoaded: (typeof katex !== "undefined" && typeof katex.render === "function"),
    rendered: st.rendered,
    errors: st.errors,
    copyErrors: st.copyErrors || 0,
    strictWarnings: st.strictWarnings || [],
    total: document.querySelectorAll(".ktx, .ktx-disp").length,
    missing: Array.prototype.slice.call(document.images).filter(function (i) {
      return !i.complete || i.naturalWidth === 0;
    }).map(function (i) { return i.getAttribute("src"); }).slice(0, 10),
    fontErrors: document.fonts ? Array.prototype.slice.call(document.fonts).filter(function (f) {
      return f.status === "error";
    }).map(function (f) { return f.family; }).slice(0, 10) : [],
    htmlEqnCount: document.querySelectorAll(".doc-title .eqn-num, .content .eqn-num").length,
    mmlEqnCount: document.querySelectorAll(".doc-title .mml-eqn-num, .content .mml-eqn-num").length,
    overflowCount: overflow.length,
    overflow: overflow.slice(0, 8),
    inlineOverflowCount: inlineOverflowCount,
    inlineOverflow: inlineOverflow,
    inlinePageOverflowCount: inlinePageOverflowCount,
    inlinePageOverflow: inlinePageOverflow
  };
}

function renderAll() {
  if (typeof katex === "undefined" || typeof katex.render !== "function") {
    return;
  }
  var strictSeen = Object.create(null);
  (window.__renderStats.strictWarnings || []).forEach(function (w) { strictSeen[w] = true; });
  document.querySelectorAll(".ktx, .ktx-disp").forEach(function (el) {
    if (el.dataset.done) { return; }
    el.dataset.done = "1";
    var isTocCopy = el.hasAttribute("data-toc-copy") || !!(el.closest && el.closest(".toc"));
    var tex = el.getAttribute("data-tex");
    if (!tex || !tex.trim()) {
      window.__renderStats.rendered++;
      return;
    }
    try {
      katex.render(tex, el, {
        displayMode: el.classList.contains("ktx-disp"),
        throwOnError: true,
        strict: function (code, msg) {
          var key = String(code) + ": " + String(msg || "");
          if (!strictSeen[key] && window.__renderStats.strictWarnings.length < 32) {
            strictSeen[key] = true;
            window.__renderStats.strictWarnings.push(key.slice(0, 140));
          }
          return "ignore";
        },
        macros: { "\\pmb": "\\boldsymbol", "\\bm": "\\boldsymbol" }
      });
      if (el.querySelector(".katex-error, .merror")) {
        var mErr = "merror: " + el.textContent.slice(0, 60);
        if (isTocCopy) {
          window.__renderStats.copyErrors++;
        } else {
          window.__renderStats.errors.push(mErr);
        }
      } else {
        window.__renderStats.rendered++;
      }
    } catch (e) {
      var errMsg = String(e).slice(0, 120);
      if (isTocCopy) {
        window.__renderStats.copyErrors++;
      } else {
        window.__renderStats.errors.push(errMsg);
      }
      el.classList.add("formula-error");
      el.setAttribute("role", "alert");
      var rawSrc = "";
      var rawB64 = el.getAttribute("data-raw-b64");
      if (rawB64) {
        try {
          var bin = atob(rawB64);
          var bytes = new Uint8Array(bin.length);
          for (var bi = 0; bi < bin.length; bi++) { bytes[bi] = bin.charCodeAt(bi); }
          rawSrc = typeof TextDecoder === "function" ? new TextDecoder("utf-8").decode(bytes) : decodeURIComponent(escape(bin));
        } catch (_) { rawSrc = ""; }
      }
      var shown = rawSrc ? rawSrc : (el.classList.contains("ktx-disp") ? "$$" + tex + "$$" : "$" + tex + "$");
      el.textContent = "公式渲染失败：" + shown;
    }
  });
}

document.addEventListener("DOMContentLoaded", function () {
  var settled = false;
  function refitPreview() {
    if (window.__printFrozen) { return; }
    fitWideFormulas();
    fitWideOverflow();
  }
  function finish() {
    if (settled) { return; }
    settled = true;
    renderAll();
    if (!window.__printFrozen) {
      fitWideFormulas();
      fitWideOverflow();
    }
    // 注意：WebView2 隐藏打印窗口（PutIsVisible(false)）会暂停 requestAnimationFrame，
    // 不能依赖 rAF 触发 __ktxDone，统一使用短定时器等布局稳定。
    setTimeout(function () {
      if (!window.__printFrozen) {
        fitWideFormulas();
        fitWideOverflow();
      }
      window.__ktxDone = true;
    }, 80);
  }

  // 先渲染触发实际用到的全部 KaTeX 字体面按需加载（含 Fraktur/Script/SansSerif/Typewriter 等）
  renderAll();
  var waits = [];
  if (document.fonts) {
    if (document.fonts.load) {
      waits.push(document.fonts.load('1em "LXGW WenKai"', (document.body.textContent || "").slice(0, 60000)));
    }
    if (document.fonts.ready) {
      waits.push(document.fonts.ready);
    }
  }
  Promise.all(waits).catch(function () {}).then(finish);
  setTimeout(finish, 5000);

  // 预览窗口尺寸变化或迟到字体完成时仅在未冻结打印布局前重排
  if (document.fonts && document.fonts.addEventListener) {
    document.fonts.addEventListener("loadingdone", refitPreview);
  }
  var fitTimer = null;
  window.addEventListener("resize", function () {
    if (window.__printFrozen) { return; }
    clearTimeout(fitTimer);
    fitTimer = setTimeout(refitPreview, 150);
  });
});
