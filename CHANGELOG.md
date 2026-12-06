# Changelog

所有 notable 变更记录在此。格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)。

## [Unreleased]

### Added

- 局域网多节点消息工具：文字、emoji、图片混排发送，文件独立成条消息
- mDNS 自动发现节点，无需配对或手输 IP
- 共享密钥与邀请码（`LM1.…`），握手时双向证明持有
- 加密传输：ChaCha20-Poly1305，每连接独立密钥，方向分离
- 首次连接确认弹窗，允许后记住该节点
- 系统剪贴板互通：纯文本与图片
- 「收到即复制」开关，默认关闭
- 消息存 SQLite，附件按设备名和日期归档到本地
- 无界面节点 `lanmsg-node`，用于在一台机器上测两个节点
- macOS 与 Windows 构建，支持从 macOS 交叉编译 Windows

### Fixed

- 连接审批的结论被丢弃，导致被允许的节点始终连不上
- mDNS 浏览被立即取消，节点互相发现不到
- 主包服务的绑定名用错，前端调用全部失败
- zeroconf 的 entries channel 被重复关闭导致崩溃
