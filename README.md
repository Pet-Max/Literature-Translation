<p align="center"><img src="images/logo.svg" width="100" alt="Literature Translation"></p>

<h1 align="center">Literature Translation</h1>

<p align="center"><b>它什么也没说，直接甩来一篇译文——“孩子，你有救了”</b></p>

<p align="center"><b>英文学术文献翻译桌面应用</b>——拖入 PDF 或 MD 即可生成带公式图表与参考文献的中文 PDF</p>

<p align="center"><b>看看效果</b>：<a href="docs/example-document-en.pdf">英文原文</a> 与 <a href="docs/example-document-cn.pdf">中文译文</a>，内容为虚构示例，非真实文献</p>

<p align="center">
  <a href="https://go.dev"><img alt="Go" src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go&logoSize=auto&label=%E8%AF%AD%E8%A8%80"></a>
  <a href="https://wails.io"><img alt="Framework" src="https://img.shields.io/badge/Framework-Wails%20v2-FF5227"></a>
  <a href="https://github.com/Pet-Max/Literature-Translation/releases"><img alt="Platform" src="https://img.shields.io/badge/Platform-Windows-lightgrey"></a>
  <a href="https://github.com/Pet-Max/Literature-Translation/releases/latest"><img alt="Release" src="https://img.shields.io/github/v/release/Pet-Max/Literature-Translation?logo=github&label=Release"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/License-MIT-blue"></a>
</p>

<p align="center">如果这个项目对你有帮助，欢迎点个 ⭐ Star，这是对我最好的认可与鼓励</p>

<p align="center">
  <a href="https://github.com/Pet-Max/Literature-Translation/stargazers">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="images/star-banner-dark.svg">
      <source media="(prefers-color-scheme: light)" srcset="images/star-banner-light.svg">
      <img alt="Star Pet-Max/Literature-Translation on GitHub" src="images/star-banner-light.svg" width="560">
    </picture>
  </a>
</p>

## 界面预览

| 默认浅色主题 | 深色主题 |
|:-:|:-:|
| ![浅色主题](images/preview-tasks-light.png) | ![深色主题](images/preview-tasks-dark.png) |

### 使用准备

- **系统**：Windows 10 或 11 64 位，精简系统如缺 WebView2 可见[常见问题](#常见问题)
- **解析服务**：[MinerU](https://mineru.net) API Token
- **翻译模型**：模型 API 地址（采用 OpenAI 兼容接口）、API Key 与模型名

### 下载安装

前往 [GitHub Releases](https://github.com/Pet-Max/Literature-Translation/releases)，可按需下载：

- **安装版** `Literature-Translation-Setup-*-windows-amd64.exe`：带安装向导与卸载程序
- **便携版** `Literature-Translation-*-windows-amd64-portable.zip`：解压即用

可选：安装前可运行[依赖检测脚本](https://github.com/Pet-Max/Literature-Translation/blob/main/scripts/depscheck.bat)检查 WebView2 与兼容模式浏览器，打开页面后点**Download raw file**保存即可，脚本为 GBK 编码，网页预览乱码属正常

### 首次配置

- 打开设置，填入 **MinerU API Token**，可点**前往 MinerU API 管理 ↗**直达获取页

- 填入**模型 API 地址、API Key 与模型名**。模型名也可点拉取模型选择

- 点击 API Token 与模型地址右侧的测试图标，两项均显示 ✓ 即就绪

### 开始使用

- 点击上传区域或拖入 **PDF 与 MD**，支持多选

- 按需切换入队模式：自动 / 翻译 / 导出

- 点**开始**处理队列或单篇任务，运行中可点**暂停**，或点卡片**立即暂停**保留断点

- 完成后点**中文 PDF**定位成品，点**打开文件夹**进入归档目录，Typst 导出失败时可点**用 WebView2 重新导出**

### 翻译规则预设

**设置 → 翻译规则**按学科内置多套预设规则，默认启用**物理**并默认折叠收起。点**展开全部预设**可查看全部，按需切换、修改或新建自定义预设

| 预设名 | 适用学科 |
|---|---|
| **物理** | 物理学、力学、天文学、光学、量子与核物理 |
| **通用学术** | 覆盖理工、医农、经管、社科与人文各学科的通用规则，也适合地学、环境、海洋、大气和测绘等未单列领域 |
| **计算机** | 计算机、人工智能、软件工程、网络安全、数据科学、信息科学 |
| **生物医学** | 生物学、基础与临床医学、口腔、公卫、药学、护理、农学、林学、生态学、食品 |
| **化学材料** | 化学、化工、材料科学、冶金、能源材料、高分子、地球化学 |
| **数学统计** | 纯数学、应用数学、统计学、运筹学、精算数学 |
| **工程技术** | 电气、电子、通信、机械、土木、水利、建筑、交通、航空航天、能源动力、环境工程、控制与自动化 |
| **经管社科** | 经济学、金融学、管理学、社会学、心理学、教育学、实证政治学、新闻传播 |
| **人文语言** | 文学、语言学、外语、历史学、考古、哲学、法学、艺术学、宗教学 |

> **选型建议**：地学、环境与农林生态类论文，按研究偏重选对应的理化生预设或**通用学术**。心理、教育和新闻传播等实证统计类论文建议选**经管社科**，法学、历史、哲学和艺术等文本、案例或理论类论文建议选**人文语言**

**环境变量配置（可选）**

凭据支持通过系统环境变量配置，优先级高于配置文件，同一项从左到右生效，重启应用后生效，环境变量中的 Token 与 API Key 不会写入 `config.json`：

| 字段 | 环境变量 |
|------|----------|
| MinerU Token | `MINERU_TOKEN` → `MINERU-TOKEN` → `MINERU_API_TOKEN` |
| LLM Key | `LLM_API_KEY` → `OPENAI_API_KEY` |
| LLM 地址 | `LLM_BASE_URL` → `OPENAI_BASE_URL` |
| LLM 模型 | `LLM_MODEL` → `OPENAI_MODEL` |

## 常见问题

- **双击 exe 弹出 SmartScreen 警告？** 应用未做代码签名，被系统拦截属正常现象，按顺序依次尝试：
  1. 点弹窗「更多信息」→「仍要运行」
  2. 右键 exe →「属性」→ 勾选「解除锁定」→ 确定后再运行
  3. 若没有「仍要运行」，在 Windows 安全中心 →「应用和浏览器控制」→「基于声誉的保护设置」里临时关闭「检查应用和文件」，运行后再恢复开启
- **双击 exe 没反应？** 通常是缺少 WebView2 运行时，界面和默认导出都依赖它。可先运行[依赖检测脚本](https://github.com/Pet-Max/Literature-Translation/blob/main/scripts/depscheck.bat)确认，再按网络情况安装[在线引导安装器](https://go.microsoft.com/fwlink/p/?LinkId=2124703)或[离线 X64 包](https://go.microsoft.com/fwlink/p/?linkid=2124701)，装完无需重启。若安装时提示主文件缺失，重新运行安装器覆盖修复即可
- **翻译报错，或 MinerU 报 A0202 / A0211？** 翻译报错先核对模型 API 地址、API Key 和模型名。MinerU 报 A0202 / A0211 表示 Token 无效或过期，到 [mineru.net「API 管理」](https://mineru.net/apiManage/token)重新生成并替换即可
- **翻译卡住或个别段失败？** 打开「日志」视图看具体报错。个别段失败会保留英文原文，未改翻译配置时重跑可直接断点续译失败段。如果全部正文段都失败，任务会直接报错中止
- **Typst 导出失败怎么办？** 先检查程序同级的 `typst/` 目录是否完整。遇到公式不支持、缺字或版面超限等报错时，只要任务卡出现「用 WebView2 重新导出」按钮，点击即可复用已有内容直接重排，无需重新解析或翻译
- **Typst 遇到异常公式，为什么有时红字继续、有时直接中止？** 分两种情况：
  - **KaTeX 本身不认识的写法** 例如 TikZ、PGFPlots 或 `\draw`、`\abs`：各类导出方式处理一致，红字保留原文并继续导出，任务卡会提示异常数量
  - **Typst 转换受限或版面放不下的公式** 例如部分自定义宏定义，或超宽行间、表内与多行环境公式：默认中止导出。若想继续生成 PDF，可在「设置 → 排版选项」选 Typst 并开启「异常公式标红继续导出」。开启后这类公式会以红色原文保留并继续导出，红字部分需自行核对。如果同时存在缺图、缺必要字体、文件读取异常，或者普通版面越界与文字裁切，导出仍会中止。命令行 `print` 可用 `-typst-formula-fallback` 临时开关
- **提示找不到 Edge 或 Chrome？** 只有手动切到「Edge / Chrome 兼容」时才需要，不影响默认的 WebView2 和内置 Typst。要用兼容模式可[安装 Edge](https://www.microsoft.com/edge/download)

## 隐私与安全

- 配置、队列与导入字体保存在 `%APPDATA%\Literature Translation\`，WebView2 缓存在 `%LOCALAPPDATA%\Literature Translation\WebView2\`，不上传也不遥测
- 文献内容仅发送至你配置的 MinerU 与 LLM 接口，断点缓存不含 API Key
- **检查更新**仅在手动点击时向 GitHub Releases API 发起一次只读请求，不后台轮询

## 开发与构建

需 Windows 10 或 11 64 位，并安装符合 [go.mod](go.mod) 版本要求的 Go。编译与运行无需 Python

| 用途 | 命令 |
|------|------|
| 获取 Typst | `powershell -ExecutionPolicy Bypass -File scripts\fetch-typst.ps1`，下载锁定版至 `build/tools/typst.exe` |
| 构建桌面端 | `scripts\build.bat`，输出至 `build/bin/Literature-Translation.exe` |
| 打包发行版 | `scripts\package.bat`，需已就绪 `typst.exe` 与 Inno Setup 6 |
| Go 检查与测试 | `go vet ./...` 与 `go test -p 1 ./...`，无需真实 API 凭据 |
| 前端 E2E 测试 | `npm ci` 后运行 `node tests/e2e_frontend.mjs`，需 Node.js 与本机 Edge 或 Chrome |

前端源码位于 `frontend/dist/`，无需单独构建，改动后重跑 `scripts\build.bat` 即可嵌入。执行 `scripts\check.bat` 可一键跑完本地检查与测试，跑前端 E2E 前需先执行 `npm ci`。缺 `build/tools/typst.exe` 时会跳过真实 Typst 测试，加 `--strict` 可做严格检查

### 命令行用法

发行包仅含桌面程序，命令行版可通过 `go run ./cmd/literature-translation` 运行或 `go build ./cmd/literature-translation` 编译：

```bash
literature-translation check                       # 预检配置与所选导出引擎
literature-translation run paper.pdf               # 解析 PDF 并翻译导出，支持 -mode、-concurrency 与 -o
literature-translation translate doc.md            # 跳过解析直接翻译 MD 并导出，支持 -concurrency 与 -o
literature-translation print doc.md                # 仅排版导出，支持 -engine、-toc、-twocolumn、-typst-formula-fallback 与 -o
literature-translation calibrate doc.md paper.pdf  # 离线重跑校准并留存 .bak 备份，扫描件会自动跳过词级改写
literature-translation font add|list|use|remove    # 管理自定义字体，use 支持 -engine
```

不带参数直接运行可查看子命令概览。各子命令后加 `-h` 可查看当前版本支持的全部参数与说明

### 代码结构与贡献

`main.go` 与 `app/` 为 Wails 界面入口与绑定层，`cmd/` 为 CLI 入口，`internal/` 存放核心包，`frontend/dist/` 为前端源码，`scripts/` 存放构建与打包脚本，`build/` 存放应用资源与安装器配置，`tests/` 为测试代码

欢迎 Fork 并提交 PR，提交前请用 `gofmt` 格式化代码并跑通本地测试

## 友情链接

<p><a href="https://linux.do"><picture><source media="(prefers-color-scheme: dark)" srcset="images/linuxdo-logo-dark.svg"><source media="(prefers-color-scheme: light)" srcset="images/linuxdo-logo-light.svg"><img alt="LINUX DO" src="images/linuxdo-logo-light.svg" height="35" align="absmiddle"></picture></a>&nbsp;&nbsp;欢迎佬友交流使用体验与反馈问题</p>

## License

[MIT](LICENSE)，第三方组件许可与溯源见发行包 `licenses/THIRD_PARTY_NOTICES.txt`
