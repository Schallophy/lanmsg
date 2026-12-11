# lanmsg

[![build](https://github.com/Schallophy/lanmsg/actions/workflows/build.yml/badge.svg)](https://github.com/Schallophy/lanmsg/actions/workflows/build.yml)

局域网内的多节点消息工具。在 Mac 上开发，在 Windows 上测试时，把报错文字、截图和文件直接发给 Mac。

全程离线，不出局域网，不需要账号。

所有节点共享一份日志：谁写的都进同一条时间线，每个节点都保存完整副本。

## 功能

| 功能 | 状态 |
|---|---|
| mDNS 自动发现节点 | 可用 |
| 加密传输（ChaCha20-Poly1305） | 可用 |
| 密钥自动生成，无需管理 | 可用 |
| 局域网内点一下加入 | 可用 |
| 手动填地址连接（mDNS 不通时） | 可用 |
| 共享日志（时间线 + 按节点/类型筛选） | 可用 |
| 文本消息（中文、emoji） | 可用 |
| 图片消息（与文字混排） | 可用 |
| 文件消息（独立一条） | 可用 |
| 逐条删除，内容真正从磁盘释放 | 可用 |
| 系统剪贴板互通（文字、图片） | 可用 |
| 容量视图（磁盘占用明细） | 可用 |
| 深色 / 浅色主题 | 可用 |
| 首次连接确认 | 可用 |
| 断点续传 | 未实现 |
| 内置截图 | 未实现（用系统截图后粘贴） |
| 富文本格式 | 未实现（只保留文字） |

## 安装

从 [Releases](https://github.com/Schallophy/lanmsg/releases) 下载对应平台的二进制。每个平台只有一个文件，前端资源已经嵌进去，没有安装步骤。

| 平台 | 文件 | 前置条件 |
|---|---|---|
| macOS Apple Silicon | `lanmsg-darwin-arm64` | 无 |
| macOS Intel | `lanmsg-darwin-amd64` | 无 |
| Windows | `lanmsg-windows-amd64.exe` | WebView2 Runtime |
| Linux x86-64 | `lanmsg-linux-amd64` | GTK4 + WebKitGTK 6.0 |
| Linux arm64 | `lanmsg-linux-arm64` | GTK4 + WebKitGTK 6.0 |

```sh
chmod +x lanmsg-darwin-arm64
./lanmsg-darwin-arm64
```

**macOS** 的二进制没有签名。第一次打开会被 Gatekeeper 拦下，用下面任一方式放行：

```sh
xattr -d com.apple.quarantine ./lanmsg-darwin-arm64
# 或者右键 → 打开 → 仍要打开
```

**Windows** 需要 WebView2 Runtime。Windows 11 自带，绝大多数 Windows 10 也已安装。缺失时从微软官网装一次即可。

**Linux** 的构建不带 CGO，GTK4 和 WebKitGTK 6.0 在运行时加载，所以要先装：

```sh
# Debian / Ubuntu
sudo apt install libgtk-4-1 libwebkitgtk-6.0-4
# Fedora
sudo dnf install gtk4 webkitgtk6.0
# Arch
sudo pacman -S gtk4 webkitgtk-6.0
```

### 自己编译

```sh
make build        # 当前平台
make build-win    # 交叉编译 Windows
make build-linux  # 交叉编译 Linux（x86-64）
make node         # 无界面节点，用于测试
```

跨平台构建用 `CGO_ENABLED=0` 加 `-tags purego`，不需要 C 工具链或目标系统的 sysroot。

## 使用

打开就能用。左侧会列出局域网里的其他机器；两台机器第一次见面时，对方会问你是否允许它加入。

**自动发现怎么工作**

两条路同时跑，任意一条找到就算找到：

1. **mDNS**（标准做法，多数网络可用）。
2. **UDP 子网广播**（端口 51998），用于组播被拦的网络。

如果两条都不通，设置里可以手动填对方的地址。

### 加入另一台机器

不需要交换密钥、邀请码或任何字符串。每台机器第一次启动会自己生成一个，你永远不用看到它。

当两台机器发现彼此但属于不同的日志时：

1. **记录少的那台**自动请求加入**记录多的那台**。
2. 对方弹窗问你是否允许。
3. 点允许，两台就合并了——后来的那台拿到全部历史，之前自己写的记录也仍然能读。

全程只有一个动作：点「允许」。

## 消息类型

- **文字**：直接输入或粘贴。带格式的内容只保留文字部分。
- **图片**：`Ctrl+V` 粘贴截图，或拖入图片文件。内联图片上限 4 MB，更大的请用文件方式发送。
- **文件**：拖入文件，作为独立一条记录发送，单文件上限 200 MB。

附件按内容哈希存储：同一张图发两次，磁盘上只有一份。

## 删除

每条记录都能单独删除，只能删自己写的。删除会：

- 把这条记录从时间线上拿走，不留占位。
- 在日志里记一条墓碑，让删除传播到每个节点，也防止内容被重新同步回来。
- 释放附件字节：当没有任何记录还引用那份附件时，文件从磁盘删除。

连着删一串相邻的记录，只会留下一条墓碑，覆盖整段。墓碑是删除唯一的成本，合并之后一段删除和一次删除差不多大。

删除不可撤销——内容真的没了，没有「恢复」。

## 同步

节点连接后交换向量时钟，各自算出对方缺什么，只请求缺的那部分。收到的记录会继续转发给其他节点，所以 A 写的记录经 B 也能到 C。已经是已知的记录不再转发，不会在网里绕圈。

所有节点最终持有完整的日志（除已删除内容外）。

## 安全模型

节点自动发现，唯一的凭据是**共享密钥**。每台机器首次启动自己生成一个，你永远不用看到它。

- 连接握手时双方各发一个随机 nonce，并用 `HMAC(密钥, nonce)` 证明自己持有密钥。
- 每次连接用握手 nonce 派生独立密钥，因此不同连接不会复用 nonce。
- 记录正文用共享密钥加密，所以**持有密钥的节点都能读**。密钥挡住的是局域网里的嗅探者，不是群内成员。
- 署名靠每条记录的 Ed25519 签名，与加密无关。

### 密钥不同怎么办

不拒绝，改成请求加入。两台机器发现彼此但密钥不同时：

1. 记录少的那台请求加入记录多的那台。
2. 对方弹窗问你是否允许。
3. 点允许，双方共享密钥，后者拿到全部历史。

安全边界因此从「知道密钥」变成「你点了允许」。这和第一次连接时的确认是同一件事，只是去掉了「必须事先知道密钥」这个前提。

换密钥时旧密钥会保留，所以加入新日志之后，加入之前写的记录仍然能读。

### 配对那一次

配对连接本身是明文的：新节点还没有密钥，没有东西可以拿来派生会话密钥。所以密钥在配对那一次传输里是裸奔的，只在局域网内、只在那一次。拿到密钥之后的连接都加密。

**不防**主动中间人攻击——这是无配对设计的固有限制，见 `docs/adr/0004-secret-model.md`。

### 为什么有时发现不到对方

mDNS 依赖局域网组播，而组播比想象中脆弱：

- 装了 Tailscale 且开启了网络扩展（`RouteAll` + `NetfilterMode: 2`）：它会在物理网卡上装一条 `224.0.0.0/4` 的 **reject 路由**，所有组播在选路阶段就被内核拒绝，连系统自带的 `dns-sd` 也收不到。报错是 `No route to host`，很有误导性——路由是对的，包是在选完之后被丢的。
- 公司网络或访客 Wi-Fi 屏蔽组播。
- 路由器不转发 224.0.0.251。

**广播兜底**：子网广播（`10.60.168.255` 这类）不受那条 reject 路由影响，因为它是普通的单播路由查表。所以即使 mDNS 被完全掐死，节点仍能通过广播发现彼此。

### Tailscale 网络

Tailscale 的机器之间**发现不到彼此**，而且这不是 bug 能修的：

- Tailscale 网卡（`utun4`）是 `/32` 点对点链路，没有广播地址——子网广播算出来就是它自己。
- 组播被物理网卡上那条 reject 路由挡住。
- 两台机器都在线、能互相 ping，但 mDNS 和广播都过不去。

所以走第三条路：读 `tailscale status --json` 拿到在线节点的 `100.x` 地址，逐个静默探测。

- 只探 Tailscale 说在线的节点，离线的探了也只是等超时。
- **探测只是问「你是谁」**，不建立连接，也不问对方用户要不要加入。对方只回一句身份，连接就断了。
  真正加入是之后的事，那时才问用户。
- 探测成功才登记；没跑 lanmsg 的机器拨号被拒，不留痕迹，不弹窗。
- 对方在另一个日志里（密钥不同）也会被登记，因为那正是「请求加入」要处理的情况。
- 每 30 秒扫一次；已经连上的不再探。

Tailscale 没装、没运行、没登录时，这一步什么也不做，不影响其它发现方式。

如果都不通，用「手动连接」填地址。

## 开发

```sh
make test        # 跑测试
make vet         # 静态检查
make build       # 构建当前平台
make build-win   # 交叉编译 Windows
make node        # 构建无界面节点，用于本机测试
```

### 在一台机器上跑两个节点

```sh
make node
INVITE=$(./bin/lanmsg-node -data /tmp/lanmsg-a -generate-invite)

./bin/lanmsg-node -data /tmp/lanmsg-a -invite "$INVITE" -name NodeA &
./bin/lanmsg-node -data /tmp/lanmsg-b -invite "$INVITE" -name NodeB &
```

`LANMSG_DATA_DIR` 环境变量可以改数据目录，这样两个节点不会共用同一个数据库。

`lanmsg-node` 从标准输入读指令：

```sh
echo "报错：TypeError"          # 写一条文字记录
echo "img /tmp/shot.png"        # 发图片
echo "file /tmp/out.log"        # 发文件
echo "del <origin>:<seq>"       # 删除一条记录
echo "cap"                      # 打印磁盘占用
```

### 目录

```
lanmsg/
├── cmd/
│   ├── lanmsg/          GUI 入口（Wails v3）
│   │   ├── main.go      应用装配
│   │   ├── service.go   前端可调用的服务层
│   │   └── frontend/    前端资源（go:embed）
│   │       └── dist/    窗口、record.js（渲染）、showcase.html（形态预览）
│   └── lanmsg-node/     无界面节点，用于测试
├── internal/
│   ├── protocol/        帧格式与消息类型
│   ├── secret/          共享密钥、密钥派生
│   ├── identity/        Ed25519 身份与署名
│   ├── transport/       加密会话与握手
│   ├── discovery/       mDNS 发现
│   ├── tailscale/       Tailscale 网络发现
│   ├── vclock/          向量时钟与缺失区间
│   ├── record/          记录模型、墓碑范围、排序
│   ├── log/             写记录、应用删除
│   ├── sync/            缺口交换
│   ├── store/           SQLite 与附件归档
│   ├── clip/            系统剪贴板
│   └── app/             业务逻辑
└── docs/adr/            关键决策记录
```

## 前端预览

改样式时，`showcase.html` 把各种消息形态摆在一页里：双方文字、边界文本、图片、文件、删除、连续消息、空状态。它用同一份 `record.js` 和 `style.css` 渲染，所以看到的就是窗口里的样子。

直接双击打开，或者：

```sh
cd cmd/lanmsg/frontend/dist && python3 -m http.server 8099
# 打开 http://127.0.0.1:8099/showcase.html
```

它不连后端，消息是写死的，按钮点了没反应——只用来对照样式。

## 技术栈

| 层 | 选型 |
|---|---|
| 语言 | Go 1.26 |
| GUI | Wails v3（系统 WebView） |
| 前端 | 原生 HTML/CSS/JS，无构建步骤 |
| 加密 | ChaCha20-Poly1305 + HKDF-SHA256 |
| 署名 | Ed25519 |
| 存储 | SQLite（`modernc.org/sqlite`，纯 Go） |
| 发现 | mDNS（`grandcat/zeroconf`） |
| 剪贴板 | `golang.design/x/clipboard`（无 cgo） |

体积：macOS 约 24 MB，Windows 约 25 MB，单文件，无外部运行时。

内存：空闲约 10 MB，突发 200 张图（21 MB）时峰值约 17 MB。可用 `LANMSG_MEMLIMIT` 调整（如 `LANMSG_MEMLIMIT=64MiB`）。

选型理由见 `docs/adr/`。
