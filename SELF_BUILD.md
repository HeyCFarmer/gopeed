# 自用加固版构建指南

本文档说明如何从源码构建一个**行为完全由你掌控**的 Gopeed：不含遥测、默认关闭统计、本地服务默认拒绝外部访问。

配套的加固改动在分支 `harden/self-use` 上，变更清单见本文末尾。

---

## 1. 关键原则

| 目标 | 做法 |
| --- | --- |
| 不产生任何遥测 | 编译时**不传** `GA4_MEASUREMENT_ID` / `GA4_API_SECRET`，并新增编译期开关 `GA4_ENABLED`（默认 `false`） |
| 不上报硬件标识 | 客户端 ID 改为随机 UUID，**不再**读取 Android ID / IDFV / systemGUID / machine-id |
| 统计默认关闭 | `extra.analyticsEnabled` 默认值由 `true` 改为 `false`，且当构建未配置统计端点时会被强制写回 `false` |
| 不向第三方代理泄露 IP | BT tracker 列表刷新由「并发竞速所有镜像」改为「官方源优先、失败才顺序回退」 |
| 本地服务不被网页/LAN 调用 | CORS 默认拒绝跨域（403），非 loopback 监听强制要求鉴权，loopback 无鉴权时校验 Host 头防 DNS rebinding |
| 扩展不能越权 | 扩展 `manifest.json` 的 author/name 校验为安全路径段；脚本入口路径禁止 `..`；WebView 禁止 `file://` |
| 文件接口不穿越 | `/fs/*` 拒绝 `..`、反斜杠与空路径，并校验最终路径仍在根目录内 |

---

## 2. 环境准备

### 2.1 必需

* Go **1.27.4**（仓库 `README` 指定版本）
* Flutter **3.41.6**（`ui/flutter/pubspec.yaml` 中 `flutter: ">=3.41.6"`、Dart `^3.11.4`）

### 2.2 Linux 桌面端额外依赖

原生 WebView 走 `cgo`，需要 **webkit2gtk 4.1**（Ubuntu 22.04+ 才有 4.1；20.04 只有 4.0）：

```bash
sudo apt install -y clang cmake ninja-build pkg-config \
    libgtk-3-dev libwebkit2gtk-4.1-dev \
    libayatana-appindicator3-1 libayatana-appindicator3-dev \
    libkeybinder-3.0-dev libfuse2
```

> **只跑 Web / Docker 版**可以完全跳过这些：`CGO_ENABLED=0` 即可构建，Flutter 侧也不需要原生工具链。

### 2.3 Docker 版额外依赖

`libwebkit2gtk-4.1-dev` 在构建阶段需要，运行阶段只需要 `libwebkit2gtk-4.1-0`。

---

## 3. 构建

> **推荐直接用一键脚本**：`./scripts/build.sh <android|linux|macos|windows|all>`。
> 完整说明见 [`scripts/README.md`](scripts/README.md)。
> 下面是需要手动执行时的等价步骤。

### 3.0 通用前提

* Go **1.27.4**
* Flutter **3.41.6**（`ui/flutter/pubspec.yaml` 里的 `flutter: ">=3.41.6"`，CI 用的就是这个版本）
  —— 用更新的 Flutter（例如 3.50.x）会导致 Android 构建失败（Gradle wrapper 版本不够）。

### 3.1 Web / Docker（推荐用于自用服务端）

```bash
cd ui/flutter
flutter pub get

# 关键：不要传 GA4_* 三个 dart-define
flutter build web --no-web-resources-cdn --release

# 把字体本地化，避免运行时访问 fonts.gstatic.com
dart ../../.github/workflows/scripts/flutter_local_font.dart

cd ../..
rm -rf cmd/web/dist && cp -r ui/flutter/build/web cmd/web/dist

CGO_ENABLED=0 go build -tags nosqlite,web -o gopeed-web ./cmd/web
```

### 3.2 桌面端（Linux / Windows / macOS）

```bash
cd ui/flutter
flutter pub get
flutter build linux   --release --no-tree-shake-icons   # 同样不要传 GA4_*
cd ../..
# 桌面端需要 cgo，按 bind/desktop 的方式构建共享库
```

### 3.3 Android / iOS

```bash
cd ui/flutter
flutter build apk --release      # 同样不要传 GA4_*
flutter build ipa --release
```

Android 的 release 签名材料只放在 `ui/flutter/android/local.properties`，
Gradle 自己读取，构建脚本不会把密码带进环境变量或 shell 历史。
详见 [`scripts/README.md`](scripts/README.md#签名材料不会经过shell)。

### 3.4 如果你确实想要统计（可选）

必须**同时**满足两个条件，且明白 `api_secret` 会被打进二进制、可被 `strings` 提取：

```bash
flutter build linux --release \
  --dart-define="GA4_ENABLED=true" \
  --dart-define="GA4_MEASUREMENT_ID=G-XXXX" \
  --dart-define="GA4_API_SECRET=yyyy"
```

即便如此上报的也只会是随机 UUID + 平台 + 版本号，**不含任何硬件标识**。

---

## 4. 启动

### 4.1 桌面端

直接启动即可。REST API 默认关闭；若要开启，务必在「设置 → API」里设置 **Token**。

### 4.2 Web / Docker

现在**非 loopback 地址必须带鉴权**，否则进程会拒绝启动：

```bash
# 仅本机访问（最省事）
./gopeed-web -A 127.0.0.1 -P 9999 -d ./storage

# 局域网访问，必须设密码
./gopeed-web -A 0.0.0.0 -P 9999 -u myuser -p 'my-strong-password' -d ./storage

# 局域网访问 + API token（给脚本用）
./gopeed-web -A 0.0.0.0 -P 9999 -u myuser -p 'my-strong-password' -T 'my-api-token' -d ./storage
```

如果你**明确知道**风险（例如只在完全可信的隔离网络里），可以显式开口子：

```bash
./gopeed-web -A 0.0.0.0 -P 9999 --allow-anonymous -d ./storage
# 会打印醒目告警：任何能访问该地址的主机都能完全控制下载器
```

Docker：

```bash
docker run -d --name gopeed \
  -p 127.0.0.1:9999:9999 \
  -v ~/gopeed/Downloads:/app/Downloads \
  -v ~/gopeed/storage:/app/storage \
  liwei2633/gopeed -u myuser -p 'my-strong-password'
```

> `docker-compose.yml` 已默认只发布到 `127.0.0.1`，并把鉴权命令写成了注释。

---

## 5. 自检清单

构建完成后按下列步骤确认加固生效。

### 5.1 确认二进制里没有遥测

```bash
grep -r "google-analytics.com" ui/flutter/build/web/   # 应无输出
strings ./gopeed-web | grep -i "GA4_API_SECRET\|mp/collect"   # 应无输出
```

### 5.2 确认服务端拒绝跨域

```bash
# 先启动一个仅本机的实例
./gopeed-web -A 127.0.0.1 -P 19999 -d ./storage &

curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:19999/api/v1/tasks
# 期望 200（无 Origin，是同源请求）

curl -s -o /dev/null -w '%{http_code}\n' -H 'Origin: https://evil.example' \
     http://127.0.0.1:19999/api/v1/tasks
# 期望 403（恶意网页被拒绝，而不是"读不到但副作用已发生"）

curl -s -o /dev/null -w '%{http_code}\n' -H 'Host: evil.example' \
     http://127.0.0.1:19999/api/v1/tasks
# 期望 403（DNS rebinding 被 Host 校验拦下）
```

### 5.3 确认非 loopback 必须鉴权

```bash
./gopeed-web -A 0.0.0.0 -P 19998 -d ./storage
# 期望：an API token or web authentication is required when the server
#        listens on a non-loopback address, bind to 127.0.0.1 instead
#        or configure a password
```

### 5.4 确认设置里的统计开关是关的

打开「设置 → 关于」，**「使用情况分析」应为关闭状态**。

---

## 6. 本次加固改动清单

### 6.1 隐私 / 遥测

| 文件 | 改动 |
| --- | --- |
| `ui/flutter/lib/util/analytics.dart` | 新增编译期开关 `GA4_ENABLED`（默认 `false`）；**删除** Android ID / IDFV / systemGUID / windows deviceId / machine-id 的读取，客户端 ID 改为随机 UUID；移除 `android_id`、`device_info_plus` 依赖引用 |
| `ui/flutter/lib/api/model/downloader_config.dart` | `analyticsEnabled` 默认值 `true` → `false` |
| `ui/flutter/lib/api/model/downloader_config.g.dart` | 反序列化缺省值 `?? true` → `?? false` |
| `ui/flutter/lib/app/application/downloader_config_init.dart` | 启动时若构建未配置统计端点，强制把存储里的 `true` 写回 `false`，让开关状态与实际行为一致 |
| `pkg/download/github_mirror.go` | tracker 列表刷新由 `githubmirror.Race`（并发打所有镜像）改为 `githubmirror.Fallback`（官方源优先，失败才顺序回退）；单候选超时 30s → 15s 以适配顺序回退 |

### 6.2 本地服务 / 鉴权

| 文件 | 改动 |
| --- | --- |
| `pkg/rest/security.go`（新增） | CORS 中间件（默认拒绝跨域，同源放行，可配置白名单）；Host 校验中间件（防 DNS rebinding）；登录失败限流器；常量时间比较（先哈希再比，避免长度泄露） |
| `pkg/rest/server.go` | 移除 `gorilla/handlers` 的 `AllowedOrigins(["*"])`；接入新的 CORS / Host 中间件；登录改为常量时间比较 + 限流；`/fs/*` 拒绝 `..`、反斜杠、空路径，并校验最终路径未离开根目录 |
| `pkg/rest/model/server.go` | 新增 `CORSOrigins` / `AllowedHosts` / `AllowAnonymous` 配置；非 loopback 监听强制要求鉴权；抽出 `IsLoopbackHost` / `IsLoopbackAddress` |
| `pkg/rest/model/result.go` | 新增 `CodeForbidden` |
| `cmd/web/flags.go`、`cmd/web/main.go` | 新增 `--allow-anonymous` 逃生开关；无鉴权且监听非 loopback 时打印醒目告警 |

### 6.3 扩展与 WebView

| 文件 | 改动 |
| --- | --- |
| `pkg/download/extension.go` | `validate()` 校验 author/name 为安全路径段、脚本入口为安全相对路径；新增 `isSafePathSegment` / `isSafeRelativePath` / `isSafeExtensionIdentity` |
| `pkg/download/downloader.go` | 从存储加载扩展时丢弃身份不合法的扩展（防止旧数据里的路径穿越） |
| `pkg/download/engine/webview/navigation.go`（新增） | WebView 导航 URL scheme 白名单（http/https/data/blob/about），**禁止 `file://`** |
| `pkg/download/engine/webview/runtime.go` | `Goto()` 前置校验 |
| `internal/webview/goprovider/provider.go` | 原生 provider 同样前置校验（纵深防御） |

### 6.4 其他

| 文件 | 改动 |
| --- | --- |
| `pkg/download/webhook.go` | webhook URL 必须是 http/https、不带凭据；重定向后重新校验 |
| `docker-compose.yml` | 默认只发布到 `127.0.0.1`；鉴权命令说明改为「网络可达时必须配置」 |
| `ui/flutter/pubspec.yaml` / `pubspec.lock` | 移除不再使用的 `android_id` 依赖 |

### 6.5 新增测试

* `pkg/rest/security_test.go` — CORS / Host / 限流 / 路径穿越的单元与端到端测试
* `pkg/download/extension_identity_test.go` — 扩展身份与脚本入口的路径穿越测试
* `pkg/download/engine/webview/navigation_test.go` — WebView scheme 白名单测试
* `pkg/download/github_mirror_test.go` — **证明官方源成功时不会联系任何镜像**（在未打补丁的代码上该测试会失败）
* `pkg/download/webhook_url_test.go` — webhook URL 校验测试
* `pkg/rest/model/server_test.go` — 新增非 loopback 鉴权规则的用例

---

## 7. 已知残留风险（本次未改）

这些不影响「自用」场景，但请知悉：

1. **REST API 仍是全权限接口**。拿到 token 的人可以创建/删除任务、读写配置、执行下载后脚本（`script.paths`）、安装扩展。本地 API 本身没有细粒度权限模型。若要跑在不可信网络上，请在前面加一层反向代理做鉴权与路径限制。
2. **`opts.path` 未做目录白名单**（`WhiteDownloadDirs` 为空时允许任意绝对路径）。这是既有设计，API 调用方是可信客户端时无害；如需收紧，用 `cmd/web` 的 `--white-download-dirs`。
3. **扩展即插件**。扩展以你的账号权限运行（可发任意网络请求、可读写其 WebView profile、可改写匹配到的下载请求）。加固版阻止了扩展**越出自己目录**和**读取本地任意文件**，但没有把扩展变成沙箱插件。只装你读过源码的扩展。
4. **`PUT /api/v1/config` 返回明文代理密码与 API token**。桌面 UI 需要这些字段才能回填设置框，因此未做脱敏。配合「非 loopback 强制鉴权」后风险可控。
5. **MCP 端点无独立凭据**，复用共享 token；浏览器 CSRF 由 Go 的 `CrossOriginProtection` 拦住，但 DNS rebinding 仍可绕过——所以务必设置 token。
6. **ed2k 默认联系硬编码的第三方服务器**（`upd.emule-security.org` 等），仅在你使用 ed2k 时触发，且可在设置里改。

---

## 8. BT 增强功能（自用版新增）

针对「老片/少种子下载慢或解析不出来」，在 `dev_me` 分支上新增了 4 项功能。
完整说明见 [`scripts/README.md`](scripts/README.md#bt-增强功能)。

| 功能 | 位置 | 作用 |
| --- | --- | --- |
| Tracker 健康检查 | 设置 → BT → 「检查 tracker 可用性」 | 逐个探测 tracker 是否可用，一键「只保留可用的 tracker」 |
| Swarm 分布视图 | 任务 → 统计（BT）→ 「查看 swarm 分布」 | 只读地查询各 tracker，展示不重复 peer 数与做种/下载人数 |
| DHT 引导节点 | 设置 → BT → 「DHT 引导节点」 | 替换内置 DHT bootstrap（国内 DHT 不通时的主要手段） |
| 元数据提供者 | 设置 → BT → 「元数据提供者」 | 磁力链无法自行解析时，从 HTTP 元数据源取种子元数据 |
| Peer 连通性测试 | 任务 → 统计（BT）→ swarm 分布 | 区分「swarm 死了」和「本地网络出不去」 |
| 查找替代源 | 任务 → 统计（BT） | 在自建索引站里找同一个发布的其它种子，带匹配度评分 |
| 编译前批量收集 | `scripts/torrent/collect_sources.py` | 事先核实好替代源清单，随构建集成进客户端 |

### 隐私设计

这 4 项功能**不新增**设备数据外泄：

- 健康检查**不使用任何 info hash**，后端以固定的假 hash 探测，tracker 只知道
  「有人检查过它的健康状况」，**不知道你在下载什么**；
- swarm 分布只对**用户已经创建的任务**使用真实 hash，且全程只读；
- 所有用户可配的地址都经过 `internal/netguard` 校验：拒绝 loopback、私网、
  link-local 目标，连接固定到已校验的地址以防 DNS 重绑定；
- DHT 引导节点与元数据提供者**默认都是空的**，不配置就不会有额外出站。

### 一条硬性约束

元数据提供者返回的文档**必须与请求的 info hash 一致**才会被采用。
否则提供者可以把完全不同的种子伪装成用户要的那个。代码里已经强制校验，
并有对应的回归测试。

---

# 九、与上游的关系

这些改动都可以整理成独立 PR 上游。优先级建议：

1. **GA4 默认关闭 + 不采集硬件标识**（隐私，影响所有用户）
2. **CORS 不再 `*`**（安全，默认配置下任意网页可读 API）
3. **tracker 刷新改用 `Fallback`**（隐私，一行改动，扩展安装本来就这么做）
4. **非 loopback 强制鉴权**（安全，但属于破坏性变更，需提前公告）
5. 扩展身份校验、WebView scheme 白名单、`/fs` 路径穿越修复
