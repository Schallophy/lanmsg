# 0003 mDNS 发现的实现细节

- 状态：已接受
- 日期：2026-12-06

## 背景

节点需要自动出现在彼此的列表里，无需手输 IP。mDNS（DNS-SD）是标准做法。

## 决策

用 `github.com/grandcat/zeroconf`，**版本必须 pin 到 `v1.0.1-0.20230119201135-e4f60f8407b1`**，不能用 `v1.0.0`。

服务类型 `_lanmsg._tcp`，域 `local.`。TXT 记录携带 `id`、`name`、`platform`、`port`、`v`、`fp`（密钥指纹）。

## 理由

### 版本必须 pin

`grandcat/zeroconf` 最后一次 push 是 2023-12-07，实际上已经停止维护。但 **Windows 上 multicast 发送的修复（PR #110）合并了却没发版**。

`v1.0.0` 在 Windows 上完全失效：`WriteTo` 发送 `ControlMessage` 不工作，修复改用 `SetMulticastInterface`。

证据来自 Dapr 维护者的 A/B/A 测试：两个 sidecar 在 Windows Wi-Fi 网络上，`zeroconf v1.0.0` 构建的版本 24 次服务调用全部返回 HTTP 500，而 `v1.0.1-0.20230119201135-e4f60f8407b1` 构建的版本全部通过。issue #130 至今未决。

本项目 pin 的这个 pseudo-version 正是 PR #110 的合并提交。

### 备选方案

`hashicorp/mdns` 维护更活跃（2026-11 还在更新），但 Windows 上有未决的 issue：#140「你们打算支持 Windows 吗」、#144「用单播而非组播发送查询」、#149「多网卡下组播接收需要指定接口」。需要手动指定网卡，不够省心。

Flutter 侧的 `bonsoir` 用的是系统原生 DNS-SD（Windows 的 `DnsServiceRegister`/`DnsServiceResolve`），严格来说更好——但那要引入 Flutter 和 Rust 构建依赖，与「轻」的要求冲突。

### Browse 的生命周期

`zeroconf.Resolver.Browse` **立即返回**，浏览在后台继续，直到 context 被取消。

这一点踩过坑：最初的实现写成

```go
go func() {
    defer cancel()
    resolver.Browse(ctx, entries)
}()
```

`defer cancel()` 在 `Browse` 返回后立刻触发，浏览随即停止，**一个节点都发现不了**。正确写法是让 `Browse` 自己跑在 goroutine 里，`cancel` 只在真正关闭时调用。

同理，`entries` channel 由 zeroconf 自己的 mainloop 关闭，代码里再关一次会 panic（`close of closed channel`）。

## 补充：广播兜底（2026-12-07）

根因查清楚了：Tailscale 开启网络扩展后，在物理网卡上装了一条 `224.0.0.0/4 → link#N` 的路由，netstat 里带 `!` 标志，也就是 **RTF_REJECT**。所有组播在选路阶段就被内核拒绝，返回 `No route to host`。子网广播不受影响，因为它是普通的单播路由查表。

所以发现层现在同时跑两条路：

1. mDNS（5353）。
2. **UDP 子网广播**（51998），每 3 秒向每个 up+broadcast 接口的子网广播地址发一次 `{"kind":"hello",...}`，带 nodeID、名字、平台、密钥指纹、端口。

两个 socket 用 `SO_REUSEPORT` 绑同一个端口，这样同一台机器上的多个节点、以及外部诊断工具可以同时监听。

细节：

- 目标地址按接口算出来（`ip | ^mask`），不用 `255.255.255.255`——那个受限广播同样会被 reject 路由挡掉。
- 拨号地址用**包的来源 IP**，不用发送方自称的地址，否则多网卡或 NAT 后面会拨到不通的地址。
- 任一发现路径找到节点就上报，同一个节点只报一次。

实测：Tailscale 开着，两个 `lanmsg-node` 进程通过广播互相发现、审批、同步成功。

## 补充：手动连接（2026-12-07）

mDNS 依赖局域网组播，而组播比想象中脆弱。实测发现：装了 Tailscale 并开启网络扩展的机器（`RouteAll: true`、`NetfilterMode: 2`），**所有** UDP 组播在网卡出口被丢弃——不只是 mDNS，SSDP 也一样，连系统自带的 `dns-sd -B` 都收不到任何服务。表现是 `sendto` 返回 `No route to host`，但这个错误名有误导性：路由表里明明有正确的组播路由，包是过了路由选择之后才被丢的。

所以不能只依赖 mDNS。设置里加了「手动连接」：填 `host` 或 `host:port`，本机直接拨过去。走的是同一条加密通道、同一套审批，只是跳过了发现这一步。

## 后果

- 依赖一个半停更的库，版本必须精确 pin，升级时要重新验证 Windows 行为。
- 某些企业网段的 VLAN 会屏蔽 mDNS，节点发现不到。现在可以在设置里手动填地址，不再卡死。
- 手动连接的地址会记住，之后像发现到的节点一样自动重试。
