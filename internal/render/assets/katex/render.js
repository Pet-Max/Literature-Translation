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

// getContainerBounds 计算元素锚点所在栏片段、表格单元格内容区与根容器（封面标题或正文）的交集。
// 不要求整个溢出元素已落入片段内，避免溢出公式/宽表反而找不到所属栏。
function getContainerBounds(el) {
  var titleEl = el.closest ? el.closest(".doc-title") : null;
  var rootEl = titleEl || document.querySelector(".content");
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

  var left = clip.left;
  var right = clip.right;
  if (!titleEl) {
    var track = getColumnTrack(rootEl, el, ax);
    if (track) {
      left = Math.max(left, track.left);
      right = Math.min(right, track.right);
    }
  }
  var baseLeft = left, baseRight = right;

  var node = el.parentElement;
  while (node && node !== rootEl && node !== document.body) {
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

// fitWideFormulas — 行间公式宽度自适应：超宽者先编号避让再缩字号，其余不动。
// 每轮先把字号与左对齐类复位到自然值再测，多次调用不累积。
function fitWideFormulas() {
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
    fitSingleDisplay(el, Math.max(6, base * 0.55), true);
  });
}

// fitWideOverflow — 打印横向溢出收口：表格（按所在栏片段）与代码块逐级适配。
function fitWideOverflow() {
  var contentEl = document.querySelector(".content");
  if (!contentEl) { return; }
  var clip = contentEl.getBoundingClientRect();
  if (!clip.width) { return; }
  contentEl.querySelectorAll("table").forEach(function (t) {
    t.classList.remove("tbl-fit");
    t.style.tableLayout = "";
    t.style.width = "";
    var bounds = getContainerBounds(t) || clip;
    var r = t.getBoundingClientRect();
    if (r.right > bounds.right + 1 || r.left < bounds.left - 1) {
      t.classList.add("tbl-fit");
      bounds = getContainerBounds(t) || clip;
      r = t.getBoundingClientRect();
      if (r.right > bounds.right + 1 || r.left < bounds.left - 1) {
        t.style.tableLayout = "fixed";
        t.style.width = "calc(100% - 4px)";
      }
    }
  });
  contentEl.querySelectorAll("pre").forEach(function (p) {
    p.style.fontSize = "";
    for (var i = 0; i < 8 && p.scrollWidth > p.clientWidth + 2; i++) {
      var cur = parseFloat(getComputedStyle(p).fontSize) || 14;
      p.style.fontSize = Math.max(6, cur * p.clientWidth / p.scrollWidth) + "px";
    }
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
  var contentEl = document.querySelector(".content");
  if (contentEl) {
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
  }

  document.querySelectorAll(".ktx-disp:not(.formula-error)").forEach(function (el) {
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
  inlines.forEach(function (el) { el.style.fontSize = ""; });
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
      if (cur <= 6.01) { return; }
      var target = ink.width > bounds.width ? bounds.width : Math.max(12, ink.width - over);
      var ratio = Math.min(0.92, target / ink.width);
      if (ink.width <= bounds.width && ratio < 0.72) { ratio = 0.72; }
      var next = Math.max(6, cur * ratio);
      el.style.fontSize = next + "px";
      if (next <= 6) { return; }
    }
  });
}

// prepareForPrint 统一打印准备入口：冻结后续异步回调，完成渲染与两阶段适配。
function prepareForPrint() {
  window.__printFrozen = true;
  renderAll();
  fitWideFormulas();
  fitWideOverflow();
  fitPrintFormulas();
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
    var pageClip = inTitle ? (titleClip && titleClip.width > 0 ? titleClip : docClip) : (contentClip && contentClip.width > 0 ? contentClip : docClip);
    if (pageClip && docClip && docClip.width > 0) {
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
  return {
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
      el.textContent = "公式渲染失败：" + tex;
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
