<p align="center"><img src="images/logo.svg" width="100" alt="Literature Translation"></p>

<h1 align="center">Literature Translation</h1>

<p align="center"><b>它什么也没说，直接甩来一篇译文——“孩子，你有救了”</b></p>

<p align="center"><b>英文学术文献翻译桌面应用</b>——拖入 PDF 或 MD 即可生成带公式图表与参考文献的中文 PDF</p>

<p align="center"><b>看看效果</b>：<a href="samples/example-document-en.pdf">英文原文</a> 与 <a href="samples/example-document-cn.pdf">中文译文</a>，内容为虚构示例，非真实文献</p>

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

## 主要功能

- **自动分流**：拖入 PDF 或 MD 自动分流，保护公式与图表，保留英文参考文献，支持实时暂停与断点续跑
- **多引擎导出**：默认使用 WebView2，可选内置 Typst 与浏览器兼容模式，Typst 仅支持单栏，失败可手动改用 WebView2 重导
- **版面与规则**：支持双语对照与双栏排版，可生成目录与切换底色，支持导入字体与自定义翻译规则

## 快速开始

### 使用准备

- **系统**：Windows 10 或 11 64 位，精简系统如缺 WebView2 可见[常见问题](#常见问题)
- **解析服务**：[MinerU](https://mineru.net) 账号与 API Token，支持精准与快速两种解析模式
- **翻译模型**：任意 OpenAI 兼容接口的 API 地址，API Key 与模型名

### 下载安装

前往 [GitHub Releases](https://github.com/Pet-Max/Literature-Translation/releases) 下载：

- **安装版** `Literature-Translation-Setup-*-windows-amd64.exe`：带安装向导与卸载程序
- **便携版** `Literature-Translation-*-windows-amd64-portable.zip`：解压即用

安装前可运行[依赖检测脚本](https://github.com/Pet-Max/Literature-Translation/blob/main/scripts/depscheck.bat)检查 WebView2 与兼容模式浏览器，打开页面后点「Download raw file」保存即可，脚本为 GBK 编码，网页预览乱码属正常

### 首次配置

1. 打开「设置 → 服务连接」，填入 MinerU API Token，可点「前往 MinerU API 管理 ↗」直达获取页
2. 填入模型 API 地址，API Key 与模型名，也可点「拉取模型」搜索选择
3. 点击 API Token 与模型地址右侧的测试图标，两项均显示 ✓ 即就绪
4. 常规设置自动保存，卡片右上角出现「✓ 已保存」后对后续新任务生效，翻译规则需点「应用到新任务」生效

### 开始使用

1. 点击上传区域或拖入 PDF 与 MD 文件，支持多选
2. 按需切换入队模式：自动 / 翻译 / 导出
3. 点「开始」处理队列或单篇任务，运行中可点顶部「暂停」等当前篇结束，或点卡片「立即暂停」保留断点
4. 完成后点「中文 PDF」定位成品，点「打开文件夹」进入归档目录，Typst 导出失败时可点「用 WebView2 重新导出」

**环境变量配置**

凭据支持通过系统环境变量覆盖，优先级高于配置文件，同一项从左到右生效，重启应用后生效，环境变量中的 Token 与 API Key 不会写入 `config.json`：

| 字段 | 环境变量 |
|------|----------|
| MinerU Token | `MINERU_TOKEN` → `MINERU-TOKEN` → `MINERU_API_TOKEN` |
| LLM Key | `LLM_API_KEY` → `OPENAI_API_KEY` |
| LLM 地址 | `LLM_BASE_URL` → `OPENAI_BASE_URL` |
| LLM 模型 | `LLM_MODEL` → `OPENAI_MODEL` |

## 常见问题

- **双击 exe 弹出 SmartScreen 警告？** 应用未做代码签名，属正常拦截，可依次尝试：
  1. 点弹窗中的「更多信息」→「仍要运行」
  2. 右键 exe →「属性」→ 勾选「解除锁定」→ 确定后再运行
  3. 若无「仍要运行」按钮，在 Windows 安全中心 →「应用和浏览器控制」→「基于声誉的保护设置」中临时关闭「检查应用和文件」，运行后再恢复
- **双击 exe 毫无反应？** 通常是缺少 WebView2 运行时，界面与默认导出均依赖它。可先跑[依赖检测脚本](https://github.com/Pet-Max/Literature-Translation/blob/main/scripts/depscheck.bat)确认，联网安装[在线引导安装器](https://go.microsoft.com/fwlink/p/?LinkId=2124703)，离线使用[离线 X64 包](https://go.microsoft.com/fwlink/p/?linkid=2124701)，装完无需重启，若提示主文件缺失则重装覆盖修复
- **Typst 导出报错？** 先确认程序同级 `typst/` 目录完整。遇 Typst 不支持的公式或超限版面时，可直接点任务卡「用 WebView2 重新导出」，基于快照重导且不重新翻译
- **提示找不到 Edge 或 Chrome？** 仅在手动切换到「Edge / Chrome 兼容」导出方式时需要，不影响默认的 WebView2 与内置 Typst 导出。如需兼容模式可[安装 Edge](https://www.microsoft.com/edge/download)
- **翻译报错或 MinerU 报 A0202 / A0211？** LLM 报错请核对模型地址，Key 与模型名，MinerU 提示 Token 无效或过期请到 [mineru.net「API 管理」](https://mineru.net/apiManage/token)重新生成
- **翻译卡住或个别段失败？** 查看「日志」视图定位原因。部分段失败会保留英文原文并支持重跑续译，全部正文段失败会直接报错

## 隐私与安全

- 配置，队列与导入字体保存在 `%APPDATA%\Literature Translation\`，WebView2 缓存在 `%LOCALAPPDATA%\Literature Translation\WebView2\`，不上传也不遥测
- 文献内容仅发送至你配置的 MinerU 与 LLM 接口，断点缓存不含 API Key
- 「检查更新」仅在手动点击时向 GitHub Releases API 发起一次只读请求，不后台轮询

## 开发与构建

需 Windows 10 或 11 64 位与 Go 1.26+，编译与运行无需 Python

| 用途 | 命令 |
|------|------|
| 获取 Typst | `powershell -ExecutionPolicy Bypass -File scripts\fetch-typst.ps1`，下载锁定版至 `build/tools/typst.exe` |
| 构建桌面端 | `scripts\build.bat`，输出至 `build/bin/Literature-Translation.exe` |
| 打包发行版 | `scripts\package.bat`，需已就绪 `typst.exe` 与 Inno Setup 6 |
| Go 检查与测试 | `go vet ./...` 与 `go test -p 1 ./...`，无需真实 API 凭据 |
| 前端 E2E 测试 | `npm ci` 后运行 `node tests/e2e_frontend.mjs`，需 Node.js 与本机 Edge 或 Chrome |

前端源码位于 `frontend/dist/`，无需单独构建，改动后重跑 `scripts\build.bat` 即可嵌入。执行 `scripts\check.bat` 可一键跑完本地检查与测试

### 命令行用法

发行包仅含桌面程序，命令行版可通过 `go run ./cmd/literature-translation` 运行或 `go build ./cmd/literature-translation` 编译：

```bash
literature-translation check                       # 预检配置与所选导出引擎
literature-translation run paper.pdf               # 全流程解析校准翻译并导出
literature-translation translate doc.md            # 跳过解析直接翻译 MD 并导出
literature-translation print doc.md                # 仅排版导出，支持 -engine webview2|typst|legacy
literature-translation calibrate doc.md paper.pdf  # 离线重跑校准并留存 .bak 备份
literature-translation font add|list|use|remove    # 管理自定义字体，use 支持 -engine
```

### 代码结构与贡献

`main.go` 与 `app/` 为 Wails 界面入口与绑定层，`cmd/` 为 CLI 入口，`internal/` 存放核心包，`frontend/dist/` 为前端源码，`scripts/` 与 `build/` 存放构建打包脚本，`tests/` 为测试代码

欢迎 Fork 并提交 PR，提交前请用 `gofmt` 格式化代码并跑通本地测试

## 友情链接

<p><a href="https://linux.do"><picture><source media="(prefers-color-scheme: dark)" srcset="images/linuxdo-logo-dark.svg"><source media="(prefers-color-scheme: light)" srcset="images/linuxdo-logo-light.svg"><img alt="LINUX DO" src="images/linuxdo-logo-light.svg" height="35" align="absmiddle"></picture></a>&nbsp;&nbsp;欢迎佬友交流使用体验与反馈问题</p>


## License

[MIT](LICENSE)，第三方组件许可与溯源见发行包 `licenses/THIRD_PARTY_NOTICES.txt`
