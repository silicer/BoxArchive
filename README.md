<p align="center">
  <img src="assets/app-icon.png" alt="BoxArchive Icon" width="112" />
</p>

<h1 align="center">BoxArchive</h1>

<p align="center">
  基于 <a href="https://github.com/egoist/mygo"><code>github.com/egoist/mygo</code></a> 纯 Go 原生 GPU UI 构建的精简 <code>sing-box</code> 客户端，界面遵循 <code>ba-frontend-style</code> 轻量级原生风格规范。
</p>

## 界面预览

### 代理管理（国旗 Emoji + 离线预览）
![代理管理界面预览](docs/preview-proxies.png)

### 订阅管理
![订阅管理界面预览](docs/preview-subscriptions.png)

### 内核管理（设置 → 内核与路径）
![内核管理界面预览](docs/preview-kernel.png)

### 运行日志（ANSI 彩色等宽 + 国旗 Emoji）
![运行日志界面预览](docs/preview-logs.png)

## 功能范围

- **代理组管理与延迟测试**：
  - 优先使用 `sing-box >= 1.14` 原生 gRPC-Web API（`services[type="api"]`），旧版本自动回退 `experimental.clash_api`；若订阅未配置控制端口，仅在 `data/work/runtime-<subID>.json` 临时注入本地回环端口与随机密钥，绝不改动原始订阅文件。
  - 支持 `selector` / `urltest` 代理组切换、单节点测速、整组测速、搜索过滤、默认/延迟升序排序及内核停止时的只读离线预览。
- **多订阅管理**：
  - 订阅链接返回完整 `sing-box` JSON 配置，支持多个订阅并随时切换当前启用项。
  - 每个订阅独立配置自动更新开关与更新间隔（小时），启动后自动补拉过期订阅。
  - 支持自定义 `User-Agent`（默认 `sing-box`）、拉取网络策略（跟随全局 / 直连 / 自定义代理）以及解析 `Subscription-Userinfo` 流量与到期信息。
- **订阅预处理/覆写与监听端口覆写**：
  - 支持全局默认预处理命令与单订阅覆盖（跟随全局 / 禁用 / 自定义），通过 `stdin → stdout` 管道处理原始订阅（缓存为 `data/profiles/<id>.raw`，修改命令后可本地重跑，并附「测试预处理」按钮）。
  - 预处理命令默认工作目录为便携 `data/` 目录（方便脚本随配置一起迁移），并注入环境变量 `BOXARCHIVE_DATA_DIR`、`BOXARCHIVE_SUB_ID`、`BOXARCHIVE_SUB_NAME`、`BOXARCHIVE_PROFILE_PATH`。
  - 「设置 → 代理与更新」支持启用「监听端口覆写」，在预处理完成后覆写运行时配置中第一个 `mixed` 入站的端口与监听地址（开启「允许局域网连接」时监听 `0.0.0.0`，否则 `127.0.0.1`）；若原配置无 `mixed` 入站则自动追加。
- **严格校验与安全重载**：
  - 保存表单参数校验 + JSON 校验 + `sing-box check` 校验；校验失败时保留旧配置并展示详细错误信息。
  - SHA-256 比对内容无变化时跳过重载；仅当当前启用订阅发生变化时备份旧配置并原子替换后重启重载。
  - 若新配置启动失败，自动回滚至上一可用备份配置并重新拉起内核。
- **ANSI 彩色日志与国旗 Emoji 字体**：
  - 默认使用等宽字体展示日志，解析 `sing-box` ANSI 颜色代码（SGR 16/256/TrueColor）并自动调整浅色背景对比度、折叠重复前置时间戳；复制到剪贴板时保持纯文本。
  - Windows / Linux 构建期自动下载并软内嵌 `Twemoji Mozilla`（`v0.7.0`，COLR v0/CPAL v0），全局及等宽字体栈将其置于系统 Emoji 回退之前，补齐国旗与彩色 Emoji 显示（macOS 保持原生 `Apple Color Emoji`）。
- **系统托盘、系统代理与自动恢复**：
  - 关闭主窗口最小化到托盘；Linux 下通过托盘菜单操作，macOS/Windows 支持左键切换窗口、右键打开菜单。
  - 右键托盘菜单支持启停、重载、切换订阅、立即更新当前/全部订阅、**系统代理开关**、开机自启与退出。
  - 系统代理自动从启用配置 `inbounds` 解析端口（优先级 `mixed` > `http` > `socks`），也支持在设置中手动覆盖；停止内核、意外崩溃或退出应用时自动关闭系统代理。
  - 记录退出前的内核运行与系统代理状态；下次启动时仅在退出前处于运行状态的情况下自动恢复启动（优先上次订阅，不可用时回退首个校验通过的本地订阅），并按需恢复系统代理。
- **开机自动启动与单实例防多开**：
  - 通过 `mygo.App.SetOpenAtLogin` 管理登录自启；自启时静默隐藏至托盘。
- **sing-box 内核管理**（位于「设置 → 内核与路径」）：
  - 手动查询并下载 `SagerNet/sing-box` GitHub Releases（支持稳定版与可选预发布版、自动匹配平台标准包、可选 GitHub 镜像前缀与代理策略、官方 SHA256 校验与解压自检）。
  - 支持在线下载版本（便携存储于 `data/cores/<tag>/`）与本地导入外部内核引用（不复制原文件，移除条目时不删除原文件）多版本共存切换。
  - 运行中切换内核前先执行 `sing-box check`，启动失败时自动回滚至上一可用内核；禁止删除正在运行的内核。
- **渲染模式与性能**：
  - 默认开启 GPU 硬件加速，关闭主窗口进入托盘时销毁窗口并释放渲染资源以降低后台内存占用。
  - 可在「设置 → 系统与外观」中手动切换软件渲染（自动预合成 1:1 静态背景图并轻量化阴影，保证滚轮流畅）。
- **便携存储**：
  - 所有状态、订阅缓存、托管内核（`data/cores/`）与运行工作目录默认保存在程序同级 `data/` 目录（`go run` 开发模式为当前工作目录 `data/`，亦可通过 `BOXARCHIVE_DATA_DIR` 覆盖）。

## 运行前提

- 运行主机需安装 `sing-box`（置于可执行文件同级目录、系统 `PATH` 中，或在设置页指定自定义路径）。
- Linux 系统托盘依赖 `libayatana-appindicator3`；自动设置系统代理支持 GNOME（`gsettings`）与 KDE Plasma（`kwriteconfig6`/`kwriteconfig5`）。

## 构建与测试

```bash
# （可选，Windows / Linux 推荐）下载并校验 Twemoji Mozilla 国旗/Emoji 字体
go run ./cmd/genassets -fonts-only
go vet ./...
go test -v -count=1 -race -ldflags="-w" ./...
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/box-archive .
# Windows amd64（自动嵌入 rsrc_windows_amd64.syso 图标资源）
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -H=windowsgui" -o dist/box-archive.exe .
```
