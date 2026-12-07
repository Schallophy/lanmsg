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
| 共享密钥与邀请码 | 可用 |
| 局域网内点一下配对 | 可用 |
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

**新机器（还没有密钥）**

打开就能用：左侧会列出局域网里的其他节点，能配对的显示空心环。点一下，对方确认后自动拿到密钥并加入日志，不用手抄邀请码。

**自动发现怎么工作**

两条路同时跑，任意一条找到就算找到：

1. **mDNS**（标准做法，多数网络可用）。
2. **UDP 子网广播**（端口 51998），用于组播被拦的网络。

如果两条都不通（比如防火墙把两个端口都挡了），还可以手动填地址：

```
192.168.1.5               # 默认端口 51999
192.168.1.5:51999         # 指定端口
```

对方地址可以问，或者看对方设置里显示的端口。手动连接和自动发现走的是同一条加密通道，对方同样要点「允许」。

**已经有密钥的机器**

在设置里点「生成新密钥」，把邀请码复制给另一台机器，对方粘贴进「采用」框即可。也可以反过来：让对方点你。

连上之后，两台机器各自写入的记录汇入同一条时间线。

左侧栏：

- **节点**：只看某个节点写的记录。
- **类型**：只看文字、图片、文件，或删除记录。
- **容量**：磁盘占用明细——记录、附件、墓碑各占多少。

左侧状态点：

| 颜色 | 含义 |
|---|---|
| 绿 | 已连接 |
| 黄 | 等待你的确认 |
| 红 | 对方拒绝，或密钥不匹配 |
| 灰 | 离线 |

首次连接时对方会弹窗问你是否允许。允许后记住该节点，之后不再打扰。

## 消息类型

- **文字**：直接输入或粘贴。带格式的内容只保留文字部分。
- **图片**：`Ctrl+V` 粘贴截图，或拖入图片文件。内联图片上限 4 MB，更大的请用文件方式发送。
- **文件**：拖入文件，作为独立一条记录发送，单文件上限 200 MB。

附件按内容哈希存储：同一张图发两次，磁盘上只有一份。

## 删除

每条记录都能单独删除，只能删自己写的。删除会：

- 清空这条记录的内容，时间线上留下「已删除」的占位。
- 在日志里追加一条墓碑记录，让删除传播到每个节点，也防止内容被重新同步回来。
- 释放附件字节：当没有任何记录还引用那份附件时，文件从磁盘删除。

删除不可撤销——内容真的没了，没有「恢复」。

## 同步

节点连接后交换向量时钟，各自算出对方缺什么，只请求缺的那部分。收到的记录会继续转发给其他节点，所以 A 写的记录经 B 也能到 C。已经是已知的记录不再转发，不会在网里绕圈。

所有节点最终持有完整的日志（除已删除内容外）。

## 安全模型

节点自动发现，无需配对。唯一的凭据是**共享密钥**：

- 密钥通过邀请码 `LM1.<base64url>.<指纹>` 传递：可以手抄粘贴，也可以让没有密钥的节点在局域网里点一下自动取。
- 配对和普通连接共用同一套确认流程：对方点「允许」才会把邀请码给出去。
- 连接握手时双方各发一个随机 nonce，并用 `HMAC(密钥, nonce)` 证明自己持有密钥。
- 密钥不一致的设备会被拒绝，并显示「密钥不匹配」。
- 每次连接用握手 nonce 派生独立密钥，因此不同连接不会复用 nonce。
- 首次连接需要你点一次「允许」。

### 为什么有时发现不到对方

mDNS 依赖局域网组播，而组播比想象中脆弱：

- 装了 Tailscale 且开启了网络扩展（`RouteAll` + `NetfilterMode: 2`）：它会在物理网卡上装一条 `224.0.0.0/4` 的 **reject 路由**，所有组播在选路阶段就被内核拒绝，连系统自带的 `dns-sd` 也收不到。报错是 `No route to host`，很有误导性——路由是对的，包是在选完之后被丢的。
- 公司网络或访客 Wi-Fi 屏蔽组播。
- 路由器不转发 224.0.0.251。

**广播兜底**：子网广播（`10.60.168.255` 这类）不受那条 reject 路由影响，因为它是普通的单播路由查表。所以即使 mDNS 被完全掐死，节点仍能通过广播发现彼此——实测在 Tailscale 开着的情况下两个进程能正常互连。

如果两个端口（mDNS 5353、广播 51998）都被挡，用「手动连接」填地址。

能防住被动嗅探和未授权节点。**不防**主动中间人攻击——这是无配对设计的固有限制，见 `docs/adr/0004-secret-model.md`。

配对连接本身是明文的：新节点还没有密钥，没有东西可以拿来派生会话密钥。所以邀请码在配对那一次传输里是裸奔的，只在局域网内、只在那一次。拿到密钥之后的连接都加密。

共享日志下的密钥作用有变化：记录正文用共享密钥加密，因此**持有密钥的节点都能读**。密钥挡住的是局域网里的嗅探者，不是群内成员。署名靠每条记录的 Ed25519 签名，与加密无关。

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
│   └── lanmsg-node/     无界面节点，用于测试
├── internal/
│   ├── protocol/        帧格式与消息类型
│   ├── secret/          共享密钥、邀请码、密钥派生
│   ├── identity/        Ed25519 身份与署名
│   ├── transport/       加密会话与握手
│   ├── discovery/       mDNS 发现
│   ├── vclock/          向量时钟与缺失区间
│   ├── record/          记录模型、墓碑范围、排序
│   ├── log/             写记录、应用删除
│   ├── sync/            缺口交换
│   ├── store/           SQLite 与附件归档
│   ├── clip/            系统剪贴板
│   └── app/             业务逻辑
└── docs/adr/            关键决策记录
```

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
