# AGENTS.md

lanmsg 的开发约定。

## 目录

| 路径 | 内容 |
|---|---|
| `cmd/lanmsg/` | GUI 入口（Wails v3）。`main.go` 装配应用，`service.go` 是前端可调用的服务层 |
| `cmd/lanmsg/frontend/dist/` | 前端静态资源，`go:embed` 进二进制。没有构建步骤，改完刷新即可 |
| `cmd/lanmsg-node/` | 无界面节点，用于在一台机器上测两个节点 |
| `internal/protocol/` | 帧格式与消息类型 |
| `internal/secret/` | 共享密钥、邀请码、密钥派生 |
| `internal/identity/` | Ed25519 身份、署名与指纹 |
| `internal/transport/` | 加密会话与握手 |
| `internal/discovery/` | mDNS 发现与广播 |
| `internal/tailscale/` | Tailscale 网络发现（`tailscale status`） |
| `internal/vclock/` | 向量时钟与缺失区间 |
| `internal/record/` | 记录模型、墓碑范围、排序 |
| `internal/log/` | 写记录、应用删除 |
| `internal/sync/` | 缺口交换与线路编码 |
| `internal/store/` | SQLite 与附件归档 |
| `internal/clip/` | 系统剪贴板封装 |
| `internal/app/` | 业务逻辑：节点、连接、共享日志 |

依赖方向：`cmd` → `app` → {`log`, `sync`, `protocol`, `transport`, `discovery`, `tailscale`, `store`, `clip`, `secret`, `record`, `vclock`, `identity`}。底层包不反向依赖 `app`。

## 数据模型

全局只有一份日志，没有私聊。每条记录用 `(origin, seq)` 标识，排序用 `(lamport, origin, seq)`。删除是一条 `KindDelete` 记录，指向 `(origin, from..to)`。详见 `docs/adr/0005-shared-log.md`。

三条不能破的性质：

1. **同一个 `(origin, seq)` 永远只有一份内容。** 记录写下去就不可改。所以不要试图「重写」一条已有记录（比如把多条墓碑合并成一条再改它的 body）——不同节点会对同一个 id 持有不同字节。
2. **删除必须能被每个节点读到。** 墓碑正文不加密。
3. **删除要真的删。** 正文置空，附件在没有记录引用时从磁盘删除。不要加「恢复」——内容已经不在了，恢复只能恢复空壳。

## 构建与测试

```sh
make test        # go test ./...
make vet         # go vet ./...
make build       # 当前平台
make build-win   # 交叉编译 Windows（CGO_ENABLED=0）
make node        # 无界面节点
```

交叉编译 Windows 用 `CGO_ENABLED=0`。macOS 上如果要 `CGO_ENABLED=0`，需要 `-tags purego`（Wails v3 的 purego 后端，v3.1.0 标为 experimental；体积只差 200KB，默认还是用 cgo）。

## 关键约束

### mDNS 版本必须精确 pin

`github.com/grandcat/zeroconf` 停在 `v1.0.1-0.20230119201135-e4f60f8407b1`。**不能升到 `v1.0.0`**——那个版本在 Windows 上 multicast 发送是坏的，节点互相发现不了。详见 `docs/adr/0003-discovery.md`。

### Tailscale 的网卡发现不了，不要试图修 broadcastTargets

`utun4` 是 `/32` 点对点链路，没有广播地址，也没有 `FlagBroadcast`。改 `broadcastTargets` 让它接受点对点接口没有意义：`/32` 的广播地址就是它自己。Tailscale 的节点靠读 `tailscale status` 发现，见 `docs/adr/0007-tailscale-discovery.md`。

### zeroconf 的 Browse 立即返回

`Resolver.Browse` 返回后浏览仍在后台继续。别在它返回后立刻 `cancel()`——那会把浏览整个停掉。`entries` channel 由 zeroconf 自己关闭，不要重复 close。

### 每连接密钥必须绑定握手 nonce

会话密钥从 secret + 双方握手 nonce 派生。只从 secret 派生的话，所有会话共用同一个 AEAD key，而帧计数器各自从 0 开始，nonce 会撞。见 `internal/transport/session.go` 的 `newSession`。

### a.ctx 在构造后不可改

`a.ctx` 在二十多处被无锁读取。`Start` 里不要再赋值它——那会与这些读取构成数据竞争。节点的生命周期由 `Close` 控制。

### 附件路径必须带附件 id

`AttachmentPath` 的路径由「设备名 + 文件名 + 日期」组成时，同名文件会互相覆盖。附件 id 必须进文件名。

### 传输的文件块必须严格连续

`appendFileChunk` 要求块的偏移正好等于上一个块的结尾。只统计「写入了多少字节」是不够的：重叠的块会让文件看起来完整，实际却留下空洞。

### Wails 绑定名

服务在 `main` 包里，FQN 是 `main.Service.Method`，不是 import 路径。改服务方法名要同步改 `cmd/lanmsg/frontend/dist/main.js` 里的 `SVC` 常量。

前端调用用 `Call.ByName("main.Service.方法名", ...args)`。

### 不要用 Wails 的剪贴板

Wails v2/v3 的剪贴板 API 只有纯文本，富文本在路线图上但没实现。要写 HTML/RTF 得自己调平台 API。理由见 `docs/adr/0002-clipboard.md`。

### 主包别跑绑定生成器

`wails3 generate bindings` 会清空目标目录。之前它把 `cmd/lanmsg/` 整个删了。生成前先提交。

## UI 约定

界面文案中文，代码标识符英文。

- 临时出现的错误和提示走 Toast，不要塞进布局流里（会顶动下方内容）。
- 常驻状态文字预留固定高度，内容在槽位内替换。
- 不在界面上解释功能怎么实现的。

## 提交

Conventional Commits。`feat:` `fix:` `docs:` `refactor:` `test:` `build:` `chore:`。
