// 从内嵌的 KaTeX 生成转换器要用的清单。只在开发期运行，产物入库；运行期不依赖 Node。
//
//   node gen/katex_tables.js <katex.min.js> <输出的 .go 文件> [--audit]
//
// 调用 KaTeX 的选项与 render.js 一致：throwOnError: true，宏 \pmb、\bm → \boldsymbol。
// 生成的表：
//   katexBundleSHA256   生成时所用 katex.min.js 的 SHA-256
//   katexMathNames      数学模式下，单独写 \name 不会得到「未定义的控制序列」的全部名字
//   katexTextNames      文本模式（\text{…} 里）下同样标准的全部名字
//   katexEnvironments   能用的环境，以及探测成功时它后面是否带一个组参数
//   katexSymbols        数学模式下能单独排出来的命令 → KaTeX 显示的字符、字形变体、是否函数名、上下标排法、间距类别
//   katexTextSymbols    文本模式下能单独排出来的命令 → 显示的字符
//   katexNotForms       「\not + 关系符」在 KaTeX 里对应的单个字符
//   katexChars          数学模式下直接写的单个原始字符 → KaTeX 显示的字符、字形变体与间距类别（与原样写入不同的才收）
//   katexRawAccents     数学模式下直接写的带重音字母 → 去重音的字母与重音符号
//   katexRawMathRejected / katexRawTextRejected  直接写时现有引擎会报错的非 ASCII 字符（公式里 / \text 里）
//   katexRawTextChars   文本模式下直接写时显示成别的字符的非 ASCII 字符
//   katexArgRejected    写在另一个命令的参数位置（不加花括号）时，现有引擎会报错的命令
//   katexScriptChars    写在对象后面的 Unicode 下标、上标字符 → 换成的普通字符
// --audit 另外把短命令名穷举一遍，核对能排出来的名字都是文件里的字面量，结果只打到标准输出。
"use strict";

const crypto = require("crypto");
const fs = require("fs");
const path = require("path");
const { spawnSync } = require("child_process");

const [, , katexPath, outPath, flag] = process.argv;
if (!katexPath || !outPath) {
  console.error("usage: node gen/katex_tables.js <katex.min.js> <out.go> [--audit]");
  process.exit(2);
}

// KaTeX 会往控制台打 strict 警告；这里全部收掉，只由 say 输出。
const say = console.log.bind(console);
console.log = console.warn = console.error = function () {};
const katex = require(path.resolve(katexPath));
const BS = String.fromCharCode(92);
const macros = {};
macros[BS + "pmb"] = BS + "boldsymbol";
macros[BS + "bm"] = BS + "boldsymbol";

function render(tex, displayMode) {
  try {
    return { ok: true, html: katex.renderToString(tex, { throwOnError: true, displayMode, macros: Object.assign({}, macros) }) };
  } catch (e) {
    return { ok: false, error: String(e.message) };
  }
}

// 「KaTeX parse error: Undefined control sequence: \name at position N: …」或「… at end of input: …」
function undefinedName(res) {
  const m = /^KaTeX parse error: Undefined control sequence: \\([a-zA-Z@]+) at (?:position|end of input)/.exec(res.error || "");
  return m ? m[1] : null;
}

// 取输出里的 MathML（无障碍输出），拆成叶子序列，忽略 <annotation>。
// 叶子的文字解码实体、去掉嵌套标记；同时记下有没有结构性的容器（重音、上下标、分数、根式、
// 表格、围框、位移、动作）——有的话就不是「单独一个符号」。只改字号的 <mstyle> 不算结构：
// \limsup 这类带 \mathrm 的函数名外面套着一层。
function mathmlLeaves(html) {
  const xml = htmlMath(html);
  if (!xml) return null;
  const leaves = [];
  const re = /<(mi|mo|mn|mtext|ms)(?=[\s/>])([^>]*?)(?:\/>|>([\s\S]*?)<\/\1>)/g;
  let m;
  while ((m = re.exec(xml))) {
    const attrs = {};
    for (const a of m[2].matchAll(/([\w:-]+)="([^"]*)"/g)) attrs[a[1]] = a[2];
    leaves.push({ tag: m[1], attrs, text: decode(m[3].replace(/<[^>]+>/g, "")) });
  }
  const structural = /<(mover|munder|munderover|mfrac|msqrt|mroot|mtable|mtr|mtd|msup|msub|msubsup|menclose|mpadded|maction|mmultiscripts|multiscripts)\b/.test(xml);
  return { leaves, structural, op: xml.includes("\u2061") };
}

function decode(text) {
  return text.replace(/&(lt|gt|amp|quot|apos|#\d+|#x[0-9a-fA-F]+);/g, (whole, name) => {
    if (name === "lt") return "<";
    if (name === "gt") return ">";
    if (name === "amp") return "&";
    if (name === "quot") return '"';
    if (name === "apos") return "'";
    const code = name[1] === "x" ? parseInt(name.slice(2), 16) : parseInt(name.slice(1), 10);
    return Number.isFinite(code) ? String.fromCodePoint(code) : whole;
  });
}

function htmlMath(html) {
  const start = html.indexOf("<math");
  const end = html.lastIndexOf("</math>");
  return start < 0 || end < 0 ? "" : html.slice(start, end).replace(/<annotation[\s\S]*?<\/annotation>/g, "");
}

// 排版输出里各个记号的间距类别（ord、rel、bin、open、close、punct、op、inner），决定它与左右邻居之间的空。
// MathML 里没有这个信息，取 HTML 输出里依次带类别名的元素的类名。
function spacingClasses(html) {
  const start = html.indexOf('class="katex-html"');
  if (start < 0) return [];
  const re = /<span class="([^"]*)"/g;
  re.lastIndex = start;
  const found = [];
  let m;
  while ((m = re.exec(html))) {
    const k = m[1].split(/\s+/).find((n) => /^m(ord|rel|bin|open|close|punct|op|inner)$/.test(n));
    if (k) found.push(k.slice(1));
  }
  return found;
}

// 单独排出来的类别。
function spacingClass(html) {
  const found = spacingClasses(html);
  return found.length ? found[0] : "";
}

// 排在 x 与 y 之间时的类别：输出里第一个带类别的元素是 x，第二个就是它（记号之间可能夹着留空的元素，不计）。
// 单独排的时候，二元运算符在式首会按普通记号处理，所以间距要放在中间量；与 x 并进同一个元素时
//（字母、数字）退回单独的类别。
function contextClass(tex, lone) {
  const res = render(tex, false);
  const found = res.ok ? spacingClasses(res.html) : [];
  return found.length >= 2 ? found[1] : lone;
}

// 去掉不影响「这是个什么符号」的叶子：函数应用符（U+2061）、纯空白、空节点。
function normalize(p) {
  const leaves = p.leaves.filter((l) => l.tag === "mi" || l.tag === "mn" || !/^[\s\u2000-\u200f\u2061-\u2064]*$/.test(l.text));
  return { leaves, structural: p.structural, op: p.op };
}

// 一个有定义的命令单独排出来后属于哪一类：symbol（一串并列的符号）、blank（什么都不显示）、
// 其它（带参数、依赖上下文或带结构性容器）返回 null。
function classify(res) {
  if (!res.ok) return null;
  const p = normalize(mathmlLeaves(res.html));
  if (!p || p.structural) return null;
  if (!p.leaves.length) return { kind: "blank" };
  // 带属性的文本节点（\textbf{…} 之类）不是符号。
  if (p.leaves.some((l) => l.tag === "ms" || (l.tag === "mtext" && Object.keys(l.attrs).length))) return null;
  const variants = new Set(p.leaves.map((l) => l.attrs.mathvariant || ""));
  if (variants.size !== 1) return null;
  // 函数名里词与词之间是一个细空（\limsup 排成「lim sup」），记成普通空格
  const text = p.leaves.map((l) => l.text).join("").replace(/\u2009/g, " ");
  // 函数名里可以有词间的空格，别的地方出现空白、或者不可见的排版符号，就不是符号。
  if (/[\u2000-\u200f\u2061-\u2064]/.test(text) || /^\s|\s$/.test(text) || /\s/.test(text) && !p.op) return null;
  // 私用区字符只存在于 KaTeX 自带的字体里，别处排不出来，不算符号。
  if (/[\ue000-\uf8ff]/.test(text)) return null;
  return { kind: "symbol", text, variant: [...variants][0], op: p.op, cls: spacingClass(res.html) };
}

const src = fs.readFileSync(katexPath, "utf8");
const sha256 = crypto.createHash("sha256").update(fs.readFileSync(katexPath)).digest("hex");
const candidates = new Set();
for (const m of src.matchAll(/\\([a-zA-Z@]+)/g)) candidates.add(m[1]);

const mathNames = [];
const textNames = [];
const symbols = [];
const blanks = [];
const textSymbols = [];
// 写在 ^、_ 或参数后面不加花括号时，现有引擎会报错的命令。
const noBare = [];
for (const name of [...candidates].sort()) {
  const N = BS + name;
  // ---- 数学模式
  const res = render(N, false);
  if (undefinedName(res) !== name) {
    mathNames.push(name);
    const c = classify(res);
    // 行间公式里带上下标，默认把上下标排在上下方的记下来（\sum、\lim 这类）；
    // 能不能接 \limits、\nolimits 另外探测（\int 可以接，但默认不排在上下方）。
    const stacked = (r) => r.ok && /<m(under|over|underover)\b/.test(htmlMath(r.html));
    const d = render(N + "_{a}^{b}", true);
    const limits = stacked(d);
    const ctrl = render(N + BS + "limits_{a}^{b}", false).ok;
    // 跟了 \nolimits 行间仍然排在上下方的，是现有引擎里的另一类对象（\sin 这类函数名）：
    // 行内要跟了 \limits 才排在上下方，行间则一定排在上下方。
    const sticky = ctrl && stacked(render(N + BS + "nolimits_{a}^{b}", true));
    const always = stacked(render(N + "_{a}^{b}", false));
    if (c && c.kind === "symbol") symbols.push({ name, text: c.text, variant: c.variant, op: c.op, limits, ctrl, sticky, always, cls: contextClass("x" + N + " y", c.cls) });
    else if (c && c.kind === "blank") blanks.push(name);
    if (name !== "left" && name !== "begin" && name !== "middle" && name !== "right" &&
        !render("x^" + N + "{a}{a}{a}{a}", false).ok) noBare.push(name);
  }
  // ---- 文本模式：带参数的命令要给了参数才谈得上能不能用，所以两种写法都试。
  // 排不出来时看原因：没定义、展开后是数学模式专用的东西、记号本身在文本模式里没有意义，
  // 这几种才算「文本模式里没有定义」；只是参数写法不对的（比如长度不对）仍然算有定义。
  // 用行间公式来试：\tag 只在行间公式里能用，它在文本模式里是有定义的。
  const t1 = render(BS + "text{" + N + "{x}}", true);
  const t3 = render(BS + "text{" + N + "{x}{y}{z}}", true);
  const rejectedToken = new RegExp("Expected 'EOF', got '\\\\" + name + "'");
  const blockedInText = (r) => !r.ok && (
    undefinedName(r) !== null ||
    /Can't use function '.*' in text mode|only in math mode|not allowed in text|Mismatched|without preceding \\left/.test(r.error) ||
    rejectedToken.test(r.error));
  if (blockedInText(t1) && blockedInText(t3)) continue;
  textNames.push(name);
  if (t1.ok) {
    const p = normalize(mathmlLeaves(t1.html));
    // 文本模式的内容整体在一个 <mtext> 里；内容是「这个命令 + x」时，去掉末尾的 x 就是命令本身。
    if (p && !p.structural && p.leaves.length === 1 && p.leaves[0].tag === "mtext" && p.leaves[0].text.endsWith("x")) {
      const text = p.leaves[0].text.slice(0, -1);
      if (text) textSymbols.push({ name, text });
    }
  }
}

// ---- 数学模式下的单个原始字符 → KaTeX 显示的字符。不收有结构含义或另有处理的：空白与 \ { } $ # % & _ ^ ' ~
const chars = [];
for (let cp = 0x21; cp < 0x7f; cp++) {
  const char = String.fromCodePoint(cp);
  if ("\\{}$#%&_~'".includes(char)) continue;
  const c = classify(render(char, false));
  if (c && c.kind === "symbol") chars.push({ char, text: c.text, variant: c.variant, cls: contextClass("x" + char + "y", c.cls) });
}

// ---- 非 ASCII 的原始字符。逐个渲染太慢，先整批渲染：整批都「原样排出来」就略过，否则对半拆开，
// 定位到具体字符后单独渲染定性。现有引擎对这类字符有一张自己的映射表：有的换成别的字符、有的加字体、
// 有的拆成「字母 + 重音」，还有的在数学或文本模式下直接报错，所以必须实测。
// 能出现映射的范围只有基本平面的非私用区和「数学字母数字符号」区，其余字符一律按文字原样排出。
// 一个原始字符单独排出来的结果：叶子序列，以及有没有结构性容器。只含一个垫高用的空盒子的不算结构
// （\vdots 那类「撑高度的垫片 + 记号」）。
function rawParse(html) {
  const xml = htmlMath(html).replace(/<mpadded[^>]*>\s*<mspace[^>]*\/>\s*<\/mpadded>/g, "");
  const leaves = [];
  const re = /<(mi|mo|mn|mtext|ms)(?=[\s/>])([^>]*?)(?:\/>|>([\s\S]*?)<\/\1>)/g;
  let m;
  while ((m = re.exec(xml))) {
    const attrs = {};
    for (const a of m[2].matchAll(/([\w:-]+)="([^"]*)"/g)) attrs[a[1]] = a[2];
    leaves.push({ tag: m[1], attrs, text: decode(m[3].replace(/<[^>]+>/g, "")) });
  }
  const structural = /<(mover|munder|munderover|mfrac|msqrt|mroot|mtable|mtr|mtd|msup|msub|msubsup|menclose|maction|mmultiscripts|multiscripts)\b/.test(xml);
  const movers = xml.match(/<mover\b[^>]*>/g) || [];
  return { leaves: normalize({ leaves }).leaves, structural, accent: movers.filter((t) => /accent="true"/.test(t)).length, movers: movers.length };
}

// 叶子是否就是「这个字符本身，不带字形变体」
const lonePlain = (p, ch) => p.leaves.length === 1 && !Object.keys(p.leaves[0].attrs).length && p.leaves[0].text === ch;

// 「字母 + 重音」：容器全是重音，第一个叶子是去掉重音后的字母（i、j 去点），其余叶子与规范分解一致
function isAccent(p, ch) {
  const nfd = [...ch.normalize("NFD")];
  if (!(p.movers > 0 && p.movers === p.accent && nfd.length === p.movers + 1 && p.leaves.length === nfd.length)) return false;
  const base = nfd[0] === "i" ? "\u0131" : nfd[0] === "j" ? "\u0237" : nfd[0];
  return p.leaves[0].text === base;
}

function recordMathRaw(ch) {
  const res = render(ch, false);
  if (!res.ok) return { kind: "err" };
  const p = rawParse(res.html);
  if (lonePlain(p, ch)) return { kind: "plain" };
  if (isAccent(p, ch)) {
    return { kind: "acc", base: p.leaves[0].text, variant: p.leaves[0].attrs.mathvariant || "", marks: [...ch.normalize("NFD")].slice(1).join("") };
  }
  if (!p.structural) {
    const variants = new Set(p.leaves.map((l) => l.attrs.mathvariant || ""));
    if (variants.size === 1) return { kind: "leaf", text: p.leaves.map((l) => l.text).join(""), variant: [...variants][0], cls: contextClass("x" + ch + "y", spacingClass(res.html)) };
  }
  return { kind: "other" };
}

function recordTextRaw(ch) {
  const res = render(BS + "text{" + ch + "}", false);
  if (!res.ok) return { kind: "err" };
  const p = rawParse(res.html);
  if (lonePlain(p, ch)) return { kind: "plain" };
  // 文字里的重音字母直接写这个字即可，由字体合成
  if (isAccent(p, ch)) return { kind: "plain" };
  if (!p.structural && p.leaves.length === 1) {
    return { kind: "leaf", text: p.leaves[0].text, variant: p.leaves[0].attrs.mathvariant || "", italic: p.leaves[0].tag === "mi" };
  }
  return { kind: "other" };
}

function batchPlain(res, chs, mode) {
  if (!res.ok) return false;
  const p = mathmlLeaves(res.html);
  if (p.structural || p.leaves.length !== chs.length) return false;
  const tags = mode === "math" ? ["mtext", "mi"] : ["mtext"];
  return p.leaves.every((l, i) => tags.includes(l.tag) && !Object.keys(l.attrs).length && l.text === chs[i]);
}

const rawMath = new Map();
const rawText = new Map();
const rawOther = [];
function scanRaw(cps, mode) {
  if (!cps.length) return;
  const chs = cps.map((cp) => String.fromCodePoint(cp));
  const tex = mode === "math" ? chs.join(" ") : chs.map((c) => BS + "text{" + c + "}").join(" ");
  if (batchPlain(render(tex, false), chs, mode)) return;
  if (cps.length === 1) {
    const r = (mode === "math" ? recordMathRaw : recordTextRaw)(chs[0]);
    if (r.kind === "other") rawOther.push((mode === "math" ? "math " : "text ") + "U+" + cps[0].toString(16));
    else if (r.kind !== "plain") (mode === "math" ? rawMath : rawText).set(cps[0], r);
    return;
  }
  const mid = cps.length >> 1;
  scanRaw(cps.slice(0, mid), mode);
  scanRaw(cps.slice(mid), mode);
}
const rawCps = [];
for (const [a, b] of [[0xa0, 0xd7ff], [0xf900, 0xffff], [0x1d400, 0x1d7ff]]) {
  for (let cp = a; cp <= b; cp++) rawCps.push(cp);
}
for (let i = 0; i < rawCps.length; i += 128) {
  const batch = rawCps.slice(i, i + 128);
  scanRaw(batch, "math");
  scanRaw(batch, "text");
}
const rawAccents = [];
const rawMathRejected = [];
const rawTextRejected = [];
const rawTextChars = [];
for (const [cp, r] of [...rawMath].sort((x, y) => x[0] - y[0])) {
  const char = String.fromCodePoint(cp);
  if (r.kind === "acc") rawAccents.push({ char, base: r.base, variant: r.variant, marks: r.marks });
  else if (r.kind === "leaf") chars.push({ char, text: r.text, variant: r.variant, cls: r.cls });
  else rawMathRejected.push(char);
}
for (const [cp, r] of [...rawText].sort((x, y) => x[0] - y[0])) {
  const char = String.fromCodePoint(cp);
  if (r.kind === "leaf") rawTextChars.push({ char, text: r.text, italic: r.italic });
  else rawTextRejected.push(char);
}

// ---- 写在另一个命令的参数位置（不加花括号）时，现有引擎会报错的命令：参数只取一个记号，而函数名自己还要参数。
// 与 katexNoBareNames 的位置不同（那是 ^、_ 后面），两张清单不能混用。
const argRejected = [];
for (const name of mathNames) {
  // 名字后面留一个空格：控制词的词法会吃掉尾随空白，不留的话 x 会并进名字里
  if (!render(BS + "hat" + BS + name + " x", false).ok) argRejected.push(name);
}

// ---- Unicode 下标、上标字符：写在对象后面时，现有引擎把它们当成上下标，内容换成对应的普通字符。
// 对照表和「哪些是下标」直接从压缩文件的源码里取出。
const scriptMapText = /\{[^{}]*"\\u208a":"\+"[^{}]*\}/.exec(src);
if (!scriptMapText) throw new Error("没有在压缩文件里找到下标、上标字符的对照表");
const subClassText = /\[\^?\\u208a[^\]]*\]/.exec(src);
const subscriptChars = subClassText ? [...subClassText[0].matchAll(/\\u([0-9a-f]{4})/g)].map((m) => String.fromCharCode(parseInt(m[1], 16))) : [];
const scriptChars = [];
// 压缩文件里的字符串字面量用的是 JS 转义（\uXXXX、\xXX），不是 JSON
const decodeJs = (body) => body.replace(/\\(u[0-9a-fA-F]{4}|x[0-9a-fA-F]{2}|[\s\S])/g, (whole, e) => {
  if (e[0] === "u" || e[0] === "x") return String.fromCharCode(parseInt(e.slice(1), 16));
  return { n: "\n", t: "\t", r: "\r", b: "\b", f: "\f", v: "\v" }[e] ?? e;
});
for (const m of scriptMapText[0].matchAll(/"((?:\\u[0-9a-f]{4}|\\.|[^"\\])*)"\s*:\s*"((?:\\u[0-9a-f]{4}|\\.|[^"\\])*)"/g)) {
  const char = decodeJs(m[1]);
  scriptChars.push({ char, text: decodeJs(m[2]), sub: subscriptChars.includes(char) });
}
scriptChars.sort((x, y) => x.char.codePointAt(0) - y.char.codePointAt(0));


// ---- 控制符号 \x：数学模式与文本模式下分别有哪些是有定义的。词法上 \x 可以是任何可打印 ASCII 字符，
// 其中 \ 本身是控制词的一部分，{}$#%&_~' 另有含义或另有探测，这里全部试一遍再由结果区分。
const ctrlMath = [];
const ctrlText = [];
for (let cp = 0x21; cp < 0x7f; cp++) {
  const char = String.fromCodePoint(cp);
  if (/[a-zA-Z]/.test(char) || char === "@") continue; // 这些开头的是控制词
  const undef = (r) => !r.ok && /^KaTeX parse error: Undefined control sequence/.test(r.error);
  if (!undef(render(BS + char, false))) ctrlMath.push(char);
  if (!undef(render(BS + "text{" + BS + char + " x}", false))) ctrlText.push(char);
}

// ---- 命名颜色命令（\blue、\blueA 这类）：它们是「\textcolor{颜色}{参数}」的简写，取各自的颜色值。
// 宏体里的 ## 是转义后的 #。\gray 的值是名字而不是十六进制，按 CSS 的 gray 取值。
const colors = [];
for (const m of src.matchAll(/"\\\\([a-z]+[A-Z]?)","\\\\textcolor\{##([0-9a-f]{6})\}\{#1\}"/g)) colors.push({ name: m[1], text: "#" + m[2] });
for (const m of src.matchAll(/"\\\\([a-z]+[A-Z]?)","\\\\textcolor\{gray\}\{#1\}"/g)) colors.push({ name: m[1], text: "#808080" });
colors.sort((a, b) => (a.name < b.name ? -1 : 1));

// ---- 环境名：候选 = 文件里引号内的标识符 + 一批已知名；分不带参数、带一个组参数两种写法试。
const envCandidates = new Set();
for (const m of src.matchAll(/"([A-Za-z]+\*?)"/g)) envCandidates.add(m[1]);
for (const n of ("align aligned alignat alignedat gather gathered equation matrix pmatrix bmatrix Bmatrix vmatrix Vmatrix " +
  "cases dcases rcases drcases smallmatrix subarray array darray split dsplit CD math displaymath multline eqnarray " +
  "flalign xalignat xxalignat alignfl IEEEeqnarray").split(" ")) envCandidates.add(n);
const environments = [];
for (const env of [...envCandidates].sort()) {
  for (const args of ["", "{c}", "{2}"]) {
    if (render(BS + "begin{" + env + "}" + args + "x" + BS + "end{" + env + "}", true).ok) {
      environments.push({ name: env, args });
      break;
    }
  }
}

// ---- \not + 符号：KaTeX 的 MathML 一律写成「原字符 + U+0338」。有预组合字符的记下来（转换器直接用它），
// 没有的由转换器叠加一条斜线。
const precomposed = new Map();
for (let cp = 0x20; cp < 0x30000; cp++) {
  if (cp >= 0xd800 && cp < 0xe000) continue;
  const ch = String.fromCodePoint(cp);
  const decomposed = ch.normalize("NFD");
  if (decomposed.length === 2 && decomposed[1] === "\u0338" && !precomposed.has(decomposed[0])) precomposed.set(decomposed[0], ch);
}
const notForms = [];
for (const base of new Set(symbols.filter((s) => [...s.text].length === 1).map((s) => s.text).concat(["=", "<", ">"]))) {
  if (precomposed.has(base)) notForms.push({ base, text: precomposed.get(base) });
}

function gostr(s) {
  let out = '"';
  for (const ch of s) {
    const cp = ch.codePointAt(0);
    if (ch === '"') out += '\\"';
    else if (ch === "\\") out += "\\\\";
    else if (ch === "\n") out += "\\n";
    else if (ch === "\r") out += "\\r";
    else if (ch === "\t") out += "\\t";
    // 组合符号、零宽字符写出来看不见，一律写成转义
    else if (cp < 0x20 || (cp >= 0x7f && cp < 0xa0) || (cp >= 0x200 && cp <= 0x36f) || (cp >= 0x200b && cp <= 0x200f) ||
        (cp >= 0x2061 && cp <= 0x2064) || cp === 0xfe0f || cp === 0xfeff) out += "\\u" + cp.toString(16).padStart(4, "0");
    else out += ch;
  }
  return out + '"';
}

const lines = [];
lines.push("// Code generated by gen/katex_tables.js from the embedded KaTeX; DO NOT EDIT.");
lines.push("");
lines.push("package typstconv");
lines.push("");
lines.push("// katexBundleSHA256 是生成这份清单时所用的 katex.min.js 的 SHA-256。内嵌文件升级后必须重新生成，");
lines.push("// 否则公式三类的判定就失去了依据。");
lines.push("const katexBundleSHA256 = " + gostr(sha256));
lines.push("");
lines.push("// katexMathNames：数学模式下，单独写 \\name 不会得到「未定义的控制序列」的全部名字（已排序）。");
lines.push("var katexMathNames = []string{");
lines.push("\t" + mathNames.map(gostr).join(", ") + ",");
lines.push("}");
lines.push("");
lines.push("// katexTextNames：文本模式（\\text{…} 里）下同样标准的全部名字（已排序）。");
lines.push("var katexTextNames = []string{");
lines.push("\t" + textNames.map(gostr).join(", ") + ",");
lines.push("}");
lines.push("");
lines.push("// katexEnv 是一个可用的环境。args 记录探测成功时它后面是否带一个组参数：\"\"、\"{c}\" 或 \"{2}\"。");
lines.push("type katexEnv struct {");
lines.push("\tname string");
lines.push("\targs string");
lines.push("}");
lines.push("");
lines.push("var katexEnvironments = []katexEnv{");
for (const e of environments) lines.push("\t{" + gostr(e.name) + ", " + gostr(e.args) + "},");
lines.push("}");
lines.push("");
lines.push("// katexSymbol 是一条「数学模式下的命令 → KaTeX 显示的字符」。variant 是 MathML 的 mathvariant");
lines.push("// （空串表示默认：字母斜体、其它正体）；op 为 true 表示它是一个函数名（如 \\sin）；limits 为 true 表示");
lines.push("// 行间公式里它的上下标默认排在上下方（如 \\sum、\\lim）；ctrl 为 true 表示它后面可以接");
lines.push("// \\limits、\\nolimits（如 \\sum、\\sin）；sticky 为 true 表示跟了 \\nolimits 行间也排在上下方（如 \\limsup）；");
lines.push("// always 为 true 表示行内公式里默认也排在上下方（如 \\plim）；");
lines.push("// class 是排版时的间距类别（ord、rel、bin、open、close、punct、op、inner）。");
lines.push("type katexSymbol struct {");
lines.push("\tname    string");
lines.push("\ttext    string");
lines.push("\tvariant string");
lines.push("\top      bool");
lines.push("\tlimits  bool");
lines.push("\tctrl    bool");
lines.push("\tsticky  bool");
lines.push("\talways  bool");
lines.push("\tclass   string");
lines.push("}");
lines.push("");
lines.push("var katexSymbols = []katexSymbol{");
for (const s of symbols) lines.push("\t{" + [s.name, s.text, s.variant].map(gostr).join(", ") + ", " + [s.op, s.limits, s.ctrl, s.sticky, s.always].join(", ") + ", " + gostr(s.cls) + "},");
lines.push("}");
lines.push("");
lines.push("// katexNoBareNames：直接写在 ^、_ 或参数后面（不加花括号）时，现有引擎会报错的命令。");
lines.push("var katexNoBareNames = []string{");
lines.push("\t" + noBare.map(gostr).join(", ") + ",");
lines.push("}");
lines.push("");
lines.push("// katexColor：一个命名颜色命令（\\blue、\\blueA 这类）对应的颜色，写成 #rrggbb。");
lines.push("type katexColor struct {");
lines.push("\tname string");
lines.push("\ttext string");
lines.push("}");
lines.push("");
lines.push("var katexColors = []katexColor{");
for (const c of colors) lines.push("\t{" + gostr(c.name) + ", " + gostr(c.text) + "},");
lines.push("}");
lines.push("");
lines.push("// katexCtrlMathNames、katexCtrlTextNames：数学模式、文本模式下有定义的控制符号 \\x（x 为单个字符）。");
lines.push("var katexCtrlMathNames = " + gostr(ctrlMath.join("")));
lines.push("");
lines.push("var katexCtrlTextNames = " + gostr(ctrlText.join("")));
lines.push("");
lines.push("// katexChar：数学模式下直接写的单个原始字符 → KaTeX 显示的字符、字形变体与间距类别。");
lines.push("// 可打印 ASCII 全收；非 ASCII 只收排法与原样写入不同的（换字符、加字形变体、拆成几个记号）。");
lines.push("type katexChar struct {");
lines.push("\tchar    string");
lines.push("\ttext    string");
lines.push("\tvariant string");
lines.push("\tclass   string");
lines.push("}");
lines.push("");
lines.push("var katexChars = []katexChar{");
for (const c of chars) lines.push("\t{" + [c.char, c.text, c.variant, c.cls].map(gostr).join(", ") + "},");
lines.push("}");
lines.push("");
lines.push("// katexTextSymbol 是一条「文本模式下的命令 → KaTeX 显示的字符」。");
lines.push("type katexTextSymbol struct {");
lines.push("\tname string");
lines.push("\ttext string");
lines.push("}");
lines.push("");
lines.push("var katexTextSymbols = []katexTextSymbol{");
for (const s of textSymbols) lines.push("\t{" + gostr(s.name) + ", " + gostr(s.text) + "},");
lines.push("}");
lines.push("");
lines.push("// katexNotForm：「\\not + base 这个字符」对应的预组合字符。没有预组合字符的由转换器叠加斜线。");
lines.push("type katexNotForm struct {");
lines.push("\tbase string");
lines.push("\ttext string");
lines.push("}");
lines.push("");
lines.push("var katexNotForms = []katexNotForm{");
for (const s of notForms) lines.push("\t{" + gostr(s.base) + ", " + gostr(s.text) + "},");
lines.push("}");
lines.push("");
lines.push("// katexRawAccent：数学模式下直接写的一个带重音的非 ASCII 字母。现有引擎把它拆成「字母 + 重音」；");
lines.push("// base 是去掉重音后的字母（variant 是它的 mathvariant），marks 是重音的组合符号（规范分解）。");
lines.push("type katexRawAccent struct {");
lines.push("\tchar    string");
lines.push("\tbase    string");
lines.push("\tvariant string");
lines.push("\tmarks   string");
lines.push("}");
lines.push("");
lines.push("var katexRawAccents = []katexRawAccent{");
for (const a of rawAccents) lines.push("\t{" + [a.char, a.base, a.variant, a.marks].map(gostr).join(", ") + "},");
lines.push("}");
lines.push("");
lines.push("// katexRawMathRejected、katexRawTextRejected：直接写在公式里（前者）或 \\\\text{…} 里（后者）时，现有引擎会报错的非 ASCII 字符。");
lines.push("var katexRawMathRejected = []string{");
lines.push("\t" + rawMathRejected.map(gostr).join(", ") + ",");
lines.push("}");
lines.push("");
lines.push("var katexRawTextRejected = []string{");
lines.push("\t" + rawTextRejected.map(gostr).join(", ") + ",");
lines.push("}");
lines.push("");
lines.push("// katexRawTextChar：文本模式下直接写的一个非 ASCII 字符，现有引擎显示成别的字符。italic 为 true 表示按数学字母斜体。");
lines.push("type katexRawTextChar struct {");
lines.push("\tchar   string");
lines.push("\ttext   string");
lines.push("\titalic bool");
lines.push("}");
lines.push("");
lines.push("var katexRawTextChars = []katexRawTextChar{");
for (const c of rawTextChars) lines.push("\t{" + gostr(c.char) + ", " + gostr(c.text) + ", " + c.italic + "},");
lines.push("}");
lines.push("");
lines.push("// katexArgRejected：写在另一个命令的参数位置（不加花括号）时，现有引擎会报错的命令。");
lines.push("// 它与 katexNoBareNames 的位置不同：那张是 ^、_ 后面，这张是 \\\\hat、\\\\overset 这类命令的参数位置。");
lines.push("var katexArgRejected = []string{");
lines.push("\t" + argRejected.map(gostr).join(", ") + ",");
lines.push("}");
lines.push("");
lines.push("// katexScriptChar：写在对象后面的 Unicode 下标、上标字符。text 是现有引擎换成的普通字符，sub 为 true 表示下标。");
lines.push("type katexScriptChar struct {");
lines.push("\tchar string");
lines.push("\ttext string");
lines.push("\tsub  bool");
lines.push("}");
lines.push("");
lines.push("var katexScriptChars = []katexScriptChar{");
for (const s of scriptChars) lines.push("\t{" + [s.char, s.text].map(gostr).join(", ") + ", " + s.sub + "},");
lines.push("}");
lines.push("");
if (rawOther.length) say("未归类的原始字符：", rawOther.join(" "));
fs.writeFileSync(outPath, lines.join("\n"), "utf8");
// 表是按列对齐的，交给 gofmt 排版；找不到 gofmt 时保持原样，使用方需要自己排版。
const fmt = spawnSync("gofmt", ["-w", path.resolve(outPath)], { stdio: "ignore" });
say("KaTeX", katex.version, "| 候选名", candidates.size,
  "| 数学模式有定义", mathNames.length, "（符号", symbols.length, "，空白", blanks.length, "，其余", mathNames.length - symbols.length - blanks.length, "）",
  "| 文本模式有定义", textNames.length, "（符号", textSymbols.length, "）| 原始字符", chars.length, "| 环境", environments.length,
  "| 不加花括号会报错", noBare.length, "| 控制符号（数学/文本）", ctrlMath.length + "/" + ctrlText.length,
  "| \\not 预组合", notForms.length, "| 原始字符（重音", rawAccents.length, "，报错", rawMathRejected.length + "/" + rawTextRejected.length,
  "，文本换字", rawTextChars.length + "）| 参数位置不加花括号会报错", argRejected.length, "| 上下标字符", scriptChars.length, "| gofmt", fmt.error ? "不可用" : "已执行");

// ---- 可选：穷举短名字，核对「能排出来的名字都是文件里的字面量」。
if (flag === "--audit") {
  const acceptedMissing = [];
  let tested = 0;
  let accepted = 0;
  const words = (alphabet, maxLen) => {
    const out = [];
    const go = (prefix) => {
      if (prefix.length) out.push(prefix);
      if (prefix.length === maxLen) return;
      for (const ch of alphabet) go(prefix + ch);
    };
    go("");
    return out;
  };
  for (const [alphabet, maxLen] of [["abcdefghijklmnopqrstuvwxyz", 4], ["abcdefghijklmnopqrstuvwxyz@", 4], ["ABCDEFGHIJKLMNOPQRSTUVWXYZ", 2]]) {
    for (const w of words(alphabet, maxLen)) {
      tested++;
      if (render(BS + w, false).ok) {
        accepted++;
        if (!candidates.has(w)) acceptedMissing.push(w);
      }
    }
  }
  say("穷举：", tested, "个名字，KaTeX 接受", accepted, "个，其中不在文件字面量里的", acceptedMissing.length, acceptedMissing.join(" "));
}
