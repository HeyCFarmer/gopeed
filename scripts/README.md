# 本地发布构建脚本

`scripts/build.sh` 在本地机器上构建与上游 CI 相同的产物：

| 目标 | 产物 | 必须在什么系统上构建 |
| --- | --- | --- |
| `android` | `Gopeed-v<ver>-android.apk` + 三个分 ABI 的 APK | 任意（有 Android SDK 即可） |
| `linux` | `.AppImage` / `.deb` / `.rpm` | Linux |
| `macos` | `.dmg` | macOS |
| `windows` | 安装包 `.exe` + 便携版 `.zip` | Windows |

产物统一放在仓库根目录的 `dist/`，文件名沿用上游发布资产的命名规则。

---

## 快速开始

```bash
# Android（唯一可以跨平台构建的目标）
./scripts/build.sh android

# Linux 桌面端
./scripts/build.sh linux

# macOS
./scripts/build.sh macos

# Windows
./scripts/build.sh windows

# 当前主机能构建的全部目标
./scripts/build.sh all
```

完整选项见 `./scripts/build.sh --help`。

---

## 依赖

### 通用

| 工具 | 版本 | 说明 |
| --- | --- | --- |
| Go | 1.27.4 | 见仓库 `README` |
| Flutter | **3.41.6** | 见 `ui/flutter/pubspec.yaml` 的 `flutter: ">=3.41.6"`，CI 用的就是这个版本 |

> **Flutter 版本必须是 3.41.6（或与之兼容的版本）。**
> 用更新的 Flutter（例如 3.50.x）构建 Android 会失败：
> `Your project's Gradle version (8.14.0) is lower than Flutter's minimum supported version of 9.3.1`。
> 脚本会在开始时打印当前 Flutter 版本并在与 pin 版本不一致时给出警告。
> 装了多个版本时用 `FLUTTER=/path/to/flutter` 指定。

### Android 额外需要

* JDK 17
* Android SDK（`platforms/android-36`、`build-tools`、`platform-tools`）
* Android NDK（`gomobile bind` 需要）
* `gomobile`（脚本会自动 `go install`）

脚本按以下顺序查找 SDK：`ANDROID_HOME` → `ANDROID_SDK_ROOT` → `~/Android/Sdk` → `~/Library/Android/sdk` → `/usr/lib/android-sdk`。

### Linux 额外需要

```bash
sudo apt install -y clang cmake ninja-build pkg-config \
    libgtk-3-dev libwebkit2gtk-4.1-dev \
    libayatana-appindicator3-1 libayatana-appindicator3-dev \
    libkeybinder-3.0-dev
```

> **webkit2gtk 4.1 需要 Ubuntu 22.04 或更新版本**（20.04 只有 4.0，不够用）。

AppImage / deb / rpm 由 [`flutter_distributor`](https://github.com/GopeedLab/flutter_distributor) 打包，脚本会自动安装它。

### macOS 额外需要

Xcode 命令行工具、`npm`（用于 `appdmg`）、`lipo`（universal 包）。

### Windows 额外需要

* Visual Studio Build Tools（含 C++ 桌面开发）
* MinGW-w64（`go env CC` 指向它）
* [Inno Setup 6](https://jrsoftware.org/isinfo.php)，且 `iscc.exe` 在 `PATH` 上
* Inno Setup 的中文语言包 `ChineseSimplified.isl` 放在
  `C:\Program Files (x86)\Inno Setup 6\Languages\`

---

## 签名材料不会经过 shell

Android 的 release 签名材料**只放在** `ui/flutter/android/local.properties` 里：

```properties
flutter.sdk=/path/to/flutter
meglobal.storeFile=keystore/meself-release.jks
meglobal.storePassword=<密码>
meglobal.keyAlias=<别名>
meglobal.keyPassword=<密码>
```

设计上的要点：

* **Gradle 自己读这个文件**（`ui/flutter/android/app/build.gradle.kts`）。
  密码既不会进入环境变量，也不会进入 shell 历史，更不会被脚本打印。
* 构建脚本只做**存在性检查**：检查这四个键名是否存在、keystore 文件能不能找到。
  检查过程**不输出任何值**（连 keystore 路径也不输出）。
* `local.properties` 已经在 `ui/flutter/android/.gitignore` 里，
  `**/*.jks` / `**/*.keystore` 也已被忽略，不会被提交。
* 想在 CI 里沿用原来的方式？`build.gradle.kts` 保留了环境变量兜底：
  `APK_KEYSTORE` / `APK_STORE_PASSWORD` / `APK_KEY_ALIAS` / `APK_KEY_PASSWORD`。
  本地构建优先读 `local.properties`。

想跳过签名（用 debug key 出一个包）：

```bash
./scripts/build.sh android --no-sign
```

---

## 遥测默认关闭

构建产物**默认不包含任何遥测**：

* 不传 `GA4_MEASUREMENT_ID` / `GA4_API_SECRET`，编译期开关 `GA4_ENABLED` 保持 `false`；
* 整条 GA4 代码路径会被编译器 tree-shake 掉，产物里连 `google-analytics.com` 这个字符串都不会出现。

自检：

```bash
grep -r "google-analytics.com" ui/flutter/build/    # 应无输出
```

确实想要统计时才显式开启（凭据从环境变量传，不会进仓库）：

```bash
GA4_MEASUREMENT_ID=G-XXXX GA4_API_SECRET=yyyy ./scripts/build.sh android --with-analytics
```

即便开启，上报的也只��随机 UUID + 平台 + 版本号，不含任何硬件标识符。

---

## 常用参数

| 参数 | 说明 |
| --- | --- |
| `--version <x.y.z>` | 覆盖版本号，默认取 `ui/flutter/pubspec.yaml` 的 `version:`。`+` 后面的部分作为 build number |
| `--debug` | 构建 debug 变体（Android 的签名检查仍然执行） |
| `--with-analytics` | 注入 GA4 遥测定义（默认关闭） |
| `--no-sign` | 仅 Android：不签名，用 debug key |
| `--no-split` | 仅 Android：只出通用 APK，不出分 ABI 包 |
| `--clean` | 构建前清掉 `ui/flutter/build`、`.dart_tool` 和 `dist` |

环境变量：`FLUTTER`、`GO`、`ANDROID_HOME`、`JAVA_HOME`、`VERSION`、
`GA4_MEASUREMENT_ID`、`GA4_API_SECRET`。

---

## 脚本不会弄脏工作区

* `gomobile bind` 会往 `go.mod`/`go.sum` 里塞 `golang.org/x/mobile`，
  脚本在调用前后会**备份并还原**这两个文件。
* 构建产物（`libgopeed.so`、`.aar`、`.dll`、`.dylib`、`host`、`updater`、
  Gradle 的 `android/build/`）都已在 `.gitignore` 中。
* `flutter_distributor` 用的 `distribute_options.yaml` 用完即删。

构建完可以这样确认工作区是干净的：

```bash
git status --short
```

---

## 常见问题

**`Your project's Gradle version ... is lower than Flutter's minimum supported version`**
Flutter 版本太新。用 3.41.6，或用 `FLUTTER=` 指定正确的 SDK。

**`Package webkit2gtk-4.1 was not found`**
系统太老（Ubuntu 20.04 只有 webkit2gtk 4.0）。升级到 22.04+，或者用 Android 目标。

**`apk-key-alias` / 签名相关报错**
`local.properties` 里四个 `meglobal.*` 键缺一不可，`meglobal.storeFile`
既可以是相对 `android/` 的路径，也可以是相对 `android/app/` 的路径或绝对路径。

**`gopeed` 命令找不到（构建完想直接跑）**
Android 之外，`cmd/gopeed` 是独立的 CLI：

```bash
go build -tags nosqlite -ldflags="-w -s" -o dist/gopeed ./cmd/gopeed
```

---

## BT 增强功能

针对「老片/少种子下载慢或解析不出来」，本地构建多了 4 项功能。

### 1. Tracker 健康检查

**设置 → BT → 「检查 tracker 可用性」**

逐个探测 tracker 是否可用，列出状态与延迟，可以一键「只保留可用的 tracker」
写回自定义 tracker 列表。

**检查不使用任何 info hash。** 后端以一个固定的假 hash 去 announce，
tracker 因此只知道「某个 IP 检查过我的健康状况」，**不知道你在下载什么**。
这一点有回归测试保证（`TestProbeTrackersHealthCheckUsesDummyHash`）。

### 2. Swarm 分布视图

**任务 → 统计（BT）→ 「查看 swarm 分布」**

用当前任务的 info hash 只读地查询各个 tracker，展示：

- 不重复的 peer 数量
- 每个 tracker 报告的做种 / 下载人数

**原理**：`.torrent` 里的 announce 列表是创建时的快照，而 tracker 维护的是
一张**全局 hash 表**——只要有 peer 曾经向它 announce 过这个 hash，它就仍然
记得这个 peer。所以直接问更多 tracker，能挖出 announce 列表够不到的 peer。

这个视图只读：不修改客户端，也不会替任务发起 announce。

### 3. DHT 引导节点

**设置 → BT → 「DHT 引导节点」**，每行一个 `host:port`。

留空则使用内置节点。国内网络下 UDP DHT 经常被限速，换成可达的引导节点
往往能直接解决「磁力链解析不出来」。

### 4. 元数据提供者

**设置 → BT → 「元数据提供者」**，每行一个 URL。

磁力链的元数据本来需要「某个 peer 先有」。配置元数据提供者后，可以从 HTTP
源直接取种子元数据。磁力链自带 `xs=` / `as=`（BEP-9）时也会自动使用。

> **返回的元数据必须与请求的 info hash 一致才会被采用**，否则提供者可以把
> 完全不同的种子伪装成用户要的那个。这一点由代码强制，并有回归测试。

### 隐私与安全

| 项 | 行为 |
| --- | --- |
| 健康检查 | 使用固定假 hash，不泄露任何 torrent 信息 |
| swarm 视图 | 只对用户已创建的任务使用真实 hash，全程只读 |
| DHT 节点 / 元数据源 | **默认空**，不配置就没有额外出站 |
| 所有用户可配地址 | 经 `internal/netguard` 校验：拒绝 loopback / 私网 / link-local，连接固定到已校验地址以防 DNS 重绑定 |

### 配套命令行工具

```bash
# 用多 tracker 探测真实 peer 分布（不依赖 GUI）
./scripts/torrent/swarm_probe.py some.torrent --fetch-lists

# 只体检 tracker，输出可直接粘贴到「自定义 tracker」
./scripts/torrent/swarm_probe.py some.torrent --fetch-lists --health-only --format gopeed
```

---

## 死源诊断与替代源查找

针对「某个种子没速度、疑似死源」，客户端里有三样工具：

### 1. Peer 连通性测试

**任务 → 统计（BT）→「查看 swarm 分布」→「测试 peer 连通性」**

它会 TCP 探测 swarm 里的每个 peer 地址，区分两种完全不同的情况：

- **peer 全部连不上** → 要么 swarm 已死（tracker 里的条目是陈旧的），
  要么本地网络出不去。地址是哪个、连不上的是哪些，界面会直接列出来。
- 只有部分连不上 → 网络部分受限，可以靠 IPv6 peer 或换网络解决。

探针只打 tracker 报出来的地址，而且会拒绝 loopback 与私网目标，
所以一个恶意 tracker 不能让客户端去扫你自己的内网服务。

### 2. 查找替代源

**任务 → 统计（BT）→「查找替代源」**

在 **设置 → BT → 替代源搜索索引站** 里配置的索引站中搜索同一个发布，
返回带**匹配度评分**的候选：

| 匹配度 | 含义 |
| --- | --- |
| 100 | 同一个 info hash，可以直接共享 peer，不需要重下 |
| 80 左右 | 大小完全一致 + 发布名一致，通常是同一个文件的不同种子 |
| 35~50 | 大小接近，可能是不同压制/版本 |
| 更低 | 基本无关，只是共享了几个标签 |

> **不会自动下载。** 不同来源不一定是同一个文件——可能是不同的剪辑、
> 不同的压制组，甚至是被人塞了东西的「同名」文件。评分和理由都摆出来，
> 由你决定。

索引站用 **Torznab API**，所以本机的 Jackett 或 Prowlarr 实例最省事：

```
名称|URL|APIKEY        # 每行一个，名称可省略
```

空列表时**不会发起任何查询**，搜索词也不会离开你配置的那个索引站。

### 3. 编译前批量收集

`scripts/torrent/collect_sources.py` 可以在编译前把替代源批量收集好，
结果写进 JSON，随构建集成进客户端：

```bash
# 用本机 Jackett 搜索
./scripts/torrent/collect_sources.py \
    --torznab http://127.0.0.1:9117/api/v2.0/indexers/all/results/torznab/api \
    --dir ~/Downloads --out alternatives.json

# 只测量各种子的 swarm 规模，不需要索引站
./scripts/torrent/collect_sources.py --dir ~/Downloads --swarm-only --out alternatives.json
```

把 `alternatives.json` 里的 `sources` 数组放进配置的
`protocolConfig.bt.preCollectedSources`，客户端搜索时会把它们与实时
搜索结果合并——这样即使运行时没有索引站，也能用上这份事先核实过的清单。
