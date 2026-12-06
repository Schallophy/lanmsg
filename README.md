# lanmsg

局域网内的多节点消息工具。在 Mac 上开发，在 Windows 上测试时，把报错文字、截图和文件直接发给 Mac。

全程离线，不出局域网，不需要账号。

## 功能

| 功能 | 状态 |
|---|---|
| mDNS 自动发现节点 | 可用 |
| 加密传输（ChaCha20-Poly1305） | 可用 |
| 共享密钥与邀请码 | 可用 |
| 文本消息（中文、emoji） | 可用 |
| 图片消息（与文字混排） | 可用 |
| 文件消息（独立一条） | 可用 |
| 系统剪贴板互通（文字、图片） | 可用 |
| 消息本地存储与附件归档 | 可用 |
| 首次连接确认 | 可用 |
| 断点续传 | 未实现 |
| 内置截图 | 未实现（用系统截图后粘贴） |
| 富文本格式 | 未实现（只保留文字） |

## 安装

macOS：

```sh
make build
./bin/lanmsg
```

Windows（从 macOS 交叉编译）：

```sh
make build-win
# 把 bin/lanmsg.exe 拷到 Windows 上运行
```

Windows 端需要 **WebView2 Runtime**。Windows 11 自带，绝大多数 Windows 10 也已安装。缺失时用 `makensis` 打 NSIS 安装包会自带 1.7MB 的引导程序兜底。

## 使用

1. 在其中一台机器上打开设置，点「生成新密钥」，复制邀请码。
2. 在另一台机器上打开设置，把邀请码粘贴进「采用」框。
3. 两台机器会在几秒内出现在左侧节点列表里。点节点开始对话。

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
- **图片**：`Ctrl+V` 粘贴截图，或拖入图片文件。图片会出现在文字中的位置。内联图片上限 4 MB，更大的请用文件方式发送。
- **文件**：拖入文件，作为独立一条消息发送，单文件上限 200 MB。

收到的图片和文件会存到本地：

```
macOS:   ~/Library/Application Support/lanmsg/files/<设备名>/<日期>/
Windows: %APPDATA%\lanmsg\files\<设备名>\<日期>\
```

点消息里的文件即可在文件管理器中定位。

## 安全模型

节点自动发现，无需配对。唯一的凭据是**共享密钥**：

- 密钥通过邀请码 `LM1.<base64url>.<指纹>` 一次性传递。
- 连接握手时双方各发一个随机 nonce，并用 `HMAC(密钥, nonce)` 证明自己持有密钥。
- 密钥不一致的设备会被拒绝，并显示「密钥不匹配」。
- 每次连接用握手 nonce 派生独立密钥，因此不同连接不会复用 nonce。
- 首��连接需要你点一次「允许」。

能防住被动嗅探和未授权节点。**不防**主动中间人攻击——这是无配对设计的固有限制，见 `docs/adr/0004-secret-model.md`。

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

`lanmsg-node` 从标准输入读指令，能驱动一段对话：

```sh
# 目标节点 id <TAB> 要发的文字
echo "<node-id> 报错：TypeError" | ./bin/lanmsg-node -data /tmp/lanmsg-b -invite "$INVITE"
# 发图片和文件
echo "<node-id> img /tmp/shot.png"   | ./bin/lanmsg-node -data /tmp/lanmsg-b -invite "$INVITE"
echo "<node-id> file /tmp/out.log"   | ./bin/lanmsg-node -data /tmp/lanmsg-b -invite "$INVITE"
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
│   ├── transport/       加密会话与握手
│   ├── discovery/       mDNS 发现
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
| 存储 | SQLite（`modernc.org/sqlite`，纯 Go） |
| 发现 | mDNS（`grandcat/zeroconf`） |
| 剪贴板 | `golang.design/x/clipboard`（无 cgo） |

体积：macOS 约 24 MB，Windows 约 25 MB，单文件，无外部运行时。

选型理由见 `docs/adr/`。
