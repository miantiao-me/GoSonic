# GoSonic

[English](README.md) | 简体中文

将 [MyGo Music 插件](https://music.egoist.dev/plugins)变成一个开箱即用的自托管 **Subsonic / OpenSubsonic** 音乐服务器，让你在 iOS、macOS、Android、Windows 和 Web 上的任意 Subsonic 播放器中搜索、浏览、播放音乐、查看滚动歌词，并管理歌单与收藏。

## GoSonic 可以帮你做什么

- **自由选择你喜欢的播放器**：支持 [MuseAmp](https://github.com/Lakr233/MuseAmp)、Feishin、Symfonium、Amperfy、Supersonic 等主流 Subsonic / OpenSubsonic 客户端，一次部署，多端畅听。
- **聚合多个音乐源**：直接从 GitHub 或本地目录安装任意 [MyGo Music 插件](https://music.egoist.dev/plugins)。每个插件自动映射为独立的音乐库目录（`MusicFolder`），既可分源浏览，也可跨源统一搜索。
- **开箱适配 MuseAmp**：检测到 MuseAmp 连接时，自动完成纯数字 ID、带时间戳 LRC 歌词、无专辑单曲兜底以及兼容 M4A 流输出，无需额外配置。
- **内置可视化 Web 控制台**：在浏览器中一站式安装/更新/卸载插件、审核权限、扫码或粘贴 Cookie 登录平台账号、修改插件配置，并查看脱敏后的实时请求日志。
- **高音质直连与按需转码**：支持无损原声直连与进度条拖动，并在客户端指定格式、码率或跳转时间时自动通过 FFmpeg 实时转码。
- **原生代理支持**：完整遵循 `HTTP_PROXY`、`HTTPS_PROXY`、`ALL_PROXY` 和 `NO_PROXY` 环境变量（支持 HTTP / HTTPS / SOCKS5），覆盖插件请求、音频/封面拉取和 GitHub 插件安装。

## 快速开始

### 方式一：Docker Compose（推荐）

官方已通过 GitHub Actions 预构建包含 FFmpeg 的多架构镜像（`linux/amd64`、`linux/arm64`），直接拉取即可运行。

1. 保存 [docker-compose.yml](docker-compose.yml)，并将 `GOSONIC_USER` 和 `GOSONIC_PASSWORD` 修改为你自己的账号密码：

```yaml
services:
  gosonic:
    image: ghcr.io/miantiao-me/gosonic:latest
    container_name: gosonic
    restart: unless-stopped
    ports:
      - "4533:4533"
    environment:
      GOSONIC_USER: "admin"
      GOSONIC_PASSWORD: "change-me-please"
      GOSONIC_LANG: "zh-CN" # 可选 en 或 zh-CN
      GOSONIC_QUALITY: "lossless" # standard | high | lossless
    volumes:
      - ./data:/data
```

2. 启动服务：

```bash
docker compose up -d
```

### 方式二：Docker 一行启动

```bash
docker run -d \
  --name gosonic \
  --restart unless-stopped \
  -p 4533:4533 \
  -e GOSONIC_USER=admin \
  -e GOSONIC_PASSWORD=change-me-please \
  -e GOSONIC_LANG=zh-CN \
  -v "$(pwd)/data:/data" \
  ghcr.io/miantiao-me/gosonic:latest
```

### 方式三：从源码编译运行

需要 Go 1.27+（如需实时转码或 MuseAmp M4A 适配，请在系统中安装 `ffmpeg`）：

```bash
git clone https://github.com/miantiao-me/GoSonic.git
cd GoSonic
go build -o gosonic ./cmd/gosonic
./gosonic serve
```

> 首次启动若未设置 `GOSONIC_PASSWORD`，GoSonic 会自动为 `admin` 生成随机密码，在启动日志中打印并写入 `./data/config.json`。

## 三步上手

### 1. 安装音乐源插件

1. 在浏览器打开 `http://<你的服务器地址>:4533/`，使用管理员账号密码登录 Web 控制台。
2. 点击右上角 **+ Add Plugin**，输入 [MyGo Music 插件目录](https://music.egoist.dev/plugins)中的 GitHub 仓库（如 `hubandad/mygo-music-netease`、`djyde/mygo-lizhi`）或本地插件目录路径。
3. 确认插件申请的网络与外部程序权限后，点击 **Confirm Install** 完成安装。

> **安全提示**：申请调用外部程序（如 `ffmpeg`、`yt-dlp`）的插件默认禁止执行，仅在确认信任该插件时在卡片上点击 **Allow** 放行。

### 2. 登录平台账号与配置插件

- 支持账号登录的插件会显示 **Sign In** 按钮，可直接在控制台内通过扫码或粘贴浏览器 Cookie 完成登录。
- 展开插件卡片底部的 **Settings & Management**，可配置插件参数、重载、检查更新或卸载插件。

### 3. 连接 Subsonic 播放器

在任意 Subsonic / OpenSubsonic 播放器中填写：

- **服务器地址**：`http://<你的服务器地址>:4533` *（部分客户端需要填 `http://<你的服务器地址>:4533/rest`）*
- **用户名 / 密码**：你设置的 `GOSONIC_USER` 与 `GOSONIC_PASSWORD`

每个已启用的插件都会显示为一个独立的**音乐文件夹（Music Folder）**，方便按音乐源筛选或全局统一搜索。

## 实用技巧

- **实时日志排查**：在控制台切换到 **Logs** 页面，可实时查看播放器发来的每一次请求与耗时（密码、Token 和 Cookie 会自动脱敏）。
- **添加普通成员账号**：可在 `<DATA_DIR>/config.json` 的 `users` 中新增 `"admin": false` 的普通账号；普通账号仅可连接 Subsonic 播放器，无法登录 Web 管理后台。
- **健康检查端点**：`GET /healthz` 无需鉴权即可返回 `200 ok`，适合配置 Docker、Kubernetes 或反向代理健康检查。
- **网络代理设置**：在 Docker 或系统环境变量中配置 `HTTP_PROXY`、`HTTPS_PROXY` 或 `ALL_PROXY`（如 `socks5://host.docker.internal:7890`），即可让全部外网请求自动走代理。

## 命令行（CLI）管理

除 Web 控制台外，也可直接通过命令行管理插件（Docker 环境可使用 `docker exec gosonic gosonic ...`）：

```bash
gosonic serve [-config path] [-data dir] [-addr :4533]
gosonic plugins list
gosonic plugins install <owner/repo|github-url|local-path>
gosonic plugins update <plugin-id>
gosonic plugins remove <plugin-id>
gosonic plugins enable <plugin-id> <true|false>
gosonic plugins grant <plugin-id> <true|false>
gosonic version
```

## 环境变量参考

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `GOSONIC_ADDR` | `:4533` | HTTP 监听地址 |
| `GOSONIC_DATA_DIR` | `./data`（Docker 中为 `/data`） | 所有持久化数据的根目录 |
| `GOSONIC_CONFIG` | `<DATA_DIR>/config.json` | 自定义 `config.json` 路径 |
| `GOSONIC_USER` | — | 创建或更新管理员用户名 |
| `GOSONIC_PASSWORD` | — | 创建或更新管理员密码 |
| `GOSONIC_LANG` | `en` | 插件本地化语言（`en` 或 `zh-CN`） |
| `GOSONIC_QUALITY` | `lossless` | 默认音质（`standard` / `high` / `lossless`） |
| `GOSONIC_FFMPEG` | `ffmpeg`（Docker 中为 `/usr/bin/ffmpeg`） | `ffmpeg` 可执行文件路径 |
| `GITHUB_TOKEN` / `GH_TOKEN` | — | 可选 GitHub Token，提高安装和更新插件时的 API 限额 |
| `HTTP_PROXY` / `HTTPS_PROXY` / `ALL_PROXY` / `NO_PROXY` | — | 出口代理设置（不区分大小写；支持 `http://`、`https://`、`socks5://`、`socks5h://`） |

## 数据目录结构

备份或迁移服务时，只需保留 `data` 数据卷即可完整恢复配置、插件与登录态：

```text
data/
├── config.json      # 服务配置与用户账号
├── state.json       # 插件启停状态与固定 MusicFolder ID
├── plugins/         # 已安装的 MyGo Music 插件
├── plugin-data/     # 插件持久化数据、设置项与登录会话
├── catalog.json     # 曲库元数据缓存与纯数字 ID 映射
├── cache/           # 封面缓存与临时转码文件
└── logs/            # 自动轮转的运行日志
```

## 免责声明

GoSonic 不内置任何音乐源、平台账号或受版权保护的音频内容，仅作为连接用户自行安装的第三方插件与 Subsonic 播放器之间的开源桥梁。请确保你的使用方式符合相关音乐平台的服务条款及所在地法律法规。

## 致谢与开源协议

- 插件运行时与领域接口改编自 [egoist/mygo-music](https://github.com/egoist/mygo-music)（GNU AGPL-3.0）。
- 依赖核心开源项目：[MoeForge/moejs](https://github.com/MoeForge/moejs)（Apache-2.0）、[Echo](https://echo.labstack.com/)（MIT）、[Pico CSS](https://picocss.com/)（MIT）、[Alpine.js](https://alpinejs.dev/)（MIT）。

本项目基于 **GNU Affero General Public License v3.0 (AGPL-3.0)** 协议开源，详见 [LICENSE](LICENSE)。
