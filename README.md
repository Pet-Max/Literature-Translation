<p align="center"><img src="images/logo.svg" width="100" alt="Literature Translation"></p>

<h1 align="center">Literature Translation</h1>

<p align="center"><b>它什么也没说，直接甩来一篇译文——“孩子，你有救了”</b></p>

<p align="center"><b>英文学术文献翻译桌面应用</b>——拖入 PDF 或 MD 即可生成带公式、图表与参考文献的中文 PDF</p>

<p align="center"><b>看看效果</b>：<a href="samples/example-document-en.pdf">英文原文</a> 与 <a href="samples/example-document-cn.pdf">中文译文</a>，内容为虚构示例，非真实文献</p>

<p align="center">
  <a href="https://go.dev"><img alt="Go" src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go&logoSize=auto&label=%E8%AF%AD%E8%A8%80"></a>
  <a href="https://wails.io"><img alt="Framework" src="https://img.shields.io/badge/Framework-Wails%20v2-FF5227"></a>
  <a href="https://github.com/Pet-Max/Literature-Translation/releases"><img alt="Platform" src="https://img.shields.io/badge/Platform-Windows-lightgrey"></a>
  <a href="https://github.com/Pet-Max/Literature-Translation/releases/latest"><img alt="Release" src="https://img.shields.io/github/v/release/Pet-Max/Literature-Translation?logo=github&label=Release"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/License-MIT-blue"></a>
</p>

<p align="center">如果这个项目对你有帮助，欢迎点个 ⭐ Star，这是对我最好的认可与鼓励。</p>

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

## 主要功能

- **智能识别与分流**：按语言和格式自动决定全流程翻译、直接翻译或仅排版导出，解析前自动拦截中文 PDF 避免浪费配额
- **长文档分片与稳健导出**：超限 PDF 自动切块并行解析并无缝合并，超大文档直出失败时自动分段打印，坏公式红字保留不中断任务
- **解析校准与公式保护**：对照原 PDF 文本层修复解析拼写、符号与表格损伤，公式整体冻结保护，参考文献自动归位并保留原文
- **规则预设与术语表**：内置「物理」与「通用学术」两套规则，支持自由编辑切换，配合术语表统一全篇译名
- **双语对照与版面定制**：支持双语对照、目录生成、双栏排版及五档中英文底色配色，设置页实时预览并原样导出
- **实时暂停与断点续跑**：译文逐段落盘，支持立即暂停、断点续译与已解析结果复用，重启后自动恢复任务列表
- **字体与归档管理**：内嵌霞鹜文楷并支持导入自定义字体，每篇文献独立归档全套产物，界面支持浅深双主题切换

## 快速开始

### 使用准备

- **系统**：Windows 10 / 11，精简系统如缺 WebView2 或 Edge 可见[常见问题](#常见问题)
- **解析服务**：[MinerU](https://mineru.net) 账号与 API Token，支持精准与快速两种解析模式
- **翻译模型**：任意 OpenAI 兼容接口的 API 地址、API Key 与模型名

### 下载安装

前往 [GitHub Releases](https://github.com/Pet-Max/Literature-Translation/releases) 下载：

- **安装版** `Literature-Translation-Setup-*-windows-amd64.exe`：带安装向导与卸载程序
- **便携版** `Literature-Translation-*-windows-amd64-portable.zip`：解压即用，默认归档目录位于程序同级目录

安装前可先下载运行[依赖检测脚本](https://github.com/Pet-Max/Literature-Translation/blob/main/scripts/depscheck.bat)检查 WebView2 与导出浏览器。打开页面后点击「Download raw file」保存即可，脚本为 GBK 编码，网页预览乱码属正常，下载运行不受影响。

### 首次配置

1. 打开「设置 → 服务连接」，填入 MinerU API Token，点服务连接下方的「前往 MinerU API 管理 ↗」可直达获取页
2. 填入模型 API 地址、API Key 与模型名，也可点「拉取模型」后直接搜索选择
3. 点击 API Token 与模型 API 地址右侧的测试图标，两项均显示 ✓ 即就绪
4. 所有改动自动保存，卡片右上角出现「✓ 已保存」即生效

### 开始使用

1. 点击上传区域或直接拖入 PDF、MD 文件，支持多选
2. 按需切换入队模式：自动 / 翻译 / 导出
3. 点顶部「开始」按队列处理，或点单张等待卡片的「开始」单跑该篇。运行中可点顶部「暂停」等当前篇结束，或点任务卡「立即暂停」保留断点
4. 完成后点「中文 PDF」在资源管理器中定位成品，点「打开文件夹」直达归档目录

**环境变量配置**

以下凭据支持通过系统环境变量配置，优先级高于配置文件，同一项按从左到右顺序生效，设置后重启应用即生效。环境变量中的 Token 与 API Key 不会写入 `config.json`：

| 字段 | 环境变量 |
|------|----------|
| MinerU Token | `MINERU_TOKEN` → `MINERU-TOKEN` → `MINERU_API_TOKEN` |
| LLM Key | `LLM_API_KEY` → `OPENAI_API_KEY` |
| LLM 地址 | `LLM_BASE_URL` → `OPENAI_BASE_URL` |
| LLM 模型 | `LLM_MODEL` → `OPENAI_MODEL` |

## 常见问题

- **双击 exe 弹出 SmartScreen 警告？** 应用未做代码签名，属正常拦截，依次尝试：
  1. 点弹窗中的「更多信息」→「仍要运行」。
  2. 若无效，右键 exe →「属性」→ 勾选「解除锁定」→ 确定后再运行。
  3. 部分系统弹窗不含「仍要运行」按钮。打开 Windows 安全中心 →「应用和浏览器控制」→「基于声誉的保护设置」，关闭「检查应用和文件」。若 Edge 下载同样被拦截，一并关闭「适用于 Microsoft Edge 的 SmartScreen」。运行成功后建议恢复开关。
- **双击 exe 毫无反应？** 通常缺少 WebView2 运行时，精简系统或 LTSC 较常见。可先运行[依赖检测脚本](https://github.com/Pet-Max/Literature-Translation/blob/main/scripts/depscheck.bat)确认，联网环境安装约 2MB 的[在线引导安装器](https://go.microsoft.com/fwlink/p/?LinkId=2124703)，离线环境用[离线 X64 包](https://go.microsoft.com/fwlink/p/?linkid=2124701)。装完无需重启，若提示「主文件缺失」，重装引导安装器覆盖修复即可。
- **提示找不到 Edge 或 Chrome？** 导出 PDF 依赖 Edge 或 Chrome 任一，不影响其他功能。已有 Chrome 时会自动改用，两者皆无时可运行[依赖检测脚本](https://github.com/Pet-Max/Literature-Translation/blob/main/scripts/depscheck.bat)确认，或直接[安装 Edge](https://www.microsoft.com/edge/download)，无需额外配置。
- **翻译报错或 MinerU 报 A0202 / A0211？** 翻译引擎已内置。LLM 报错请核对模型地址、Key 与模型名。MinerU 提示 Token 无效或过期请到 [mineru.net「API 管理」](https://mineru.net/apiManage/token)重新生成并粘贴重测。
- **翻译卡住或个别段失败？** 查看「日志」视图可定位解析、重试与导出全过程。失败段会保留英文原文并标注，直接重跑即可断点续译。

## 隐私与安全

- 配置、凭据与任务队列存放在本机 `%APPDATA%\Literature Translation\` 下的 `config.json` 与 `queue.json`，不上传、不遥测
- 文献内容仅发送至你配置的 MinerU 与 LLM 接口，断点缓存不含 API Key
- 「检查更新」仅在手动点击时向 GitHub Releases API 发起一次只读请求，不后台轮询，不附带本机数据

## 开发与构建

面向自行编译、使用命令行或参与贡献的开发者，需 Windows 10 / 11 与 Go 1.26+，编译和运行主程序无需 Python。

| 用途 | 命令 |
|------|------|
| 构建桌面端 | `scripts\build.bat`，输出至 `build/bin/Literature-Translation.exe` |
| Go 检查与测试 | `go vet ./... && go test ./...`，本地运行，无需真实 API 凭据 |
| 前端 E2E 测试 | `npm ci && node tests/e2e_frontend.mjs`，可选，需 Node.js 与 Chrome / Edge |

前端源码位于 `frontend/dist/`，无需单独构建，改动后重跑 `scripts\build.bat` 即可嵌入程序。如需一键运行含工作流检查在内的全部本地校验，可执行 `scripts\check.bat`，其中工作流检查需本机具备 Python。

### 命令行用法

发行包仅含桌面程序，命令行版与 GUI 共用 `internal/pipeline`，可通过 `go run ./cmd/literature-translation` 运行或 `go build ./cmd/literature-translation` 编译：

```bash
literature-translation check                       # 预检配置与环境
literature-translation run paper.pdf               # 全流程解析、校准、翻译并导出
literature-translation translate doc.md            # 跳过解析，直接翻译 MD 并导出
literature-translation print doc.md                # 仅排版导出 PDF
literature-translation calibrate doc.md paper.pdf  # 离线重跑校准并留存 .bak 备份
literature-translation font add|list|use|remove    # 管理自定义字体
```

### 代码结构与贡献

`main.go` 与 `app/` 为 Wails GUI 入口及绑定层，`cmd/literature-translation/` 为 CLI 入口，`internal/` 存放解析、校准、翻译引擎与渲染导出核心包，`frontend/dist/` 为前端源码，`tests/` 包含测试与模拟壳。

欢迎 Fork 仓库并建分支提交 PR。提交前请用 `gofmt` 格式化代码并跑通本地测试，若新增了 Wails Go 绑定方法，需同步在 `tests/gui_preview/gui_shim.js` 补齐同名 mock。

## 友情链接

<p><a href="https://linux.do"><picture><source media="(prefers-color-scheme: dark)" srcset="images/linuxdo-logo-dark.svg"><source media="(prefers-color-scheme: light)" srcset="images/linuxdo-logo-light.svg"><img alt="LINUX DO" src="images/linuxdo-logo-light.svg" height="40" align="absmiddle"></picture></a>&nbsp;&nbsp;欢迎佬友交流使用体验、反馈问题</p>

## License

[MIT](LICENSE)
