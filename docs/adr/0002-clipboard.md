# 0002 剪贴板方案

- 状态：已接受
- 日期：2026-12-06

## 背景

工具的原始用途是「把报错信息、截图从 Windows 复制到 Mac」。报错文本常常带格式（从 IDE 或报错弹窗复制来的），理想情况下应该原样带过去。

但需求后来明确简化为：**「像社交软件一样发文字、emoji、图片混在一起」**，不需要全功能富文本编辑器。

## 决策

**只处理纯文本和图片两种剪贴板格式，不碰 HTML / RTF flavor。**

用 `golang.design/x/clipboard` v0.11.0，它在 macOS 和 Windows 上都是 cgo-free（macOS 侧走 `purego` 调 Objective-C 运行时，Windows 侧走 `syscall`），并且把 `text/html` 映射到 macOS 的 `public.html`。

## 理由

原方案（真正的富文本）需要跨平台原生桥接：

- macOS：`NSPasteboard` 的 `public.html` flavor
- Windows：`CF_HTML`，需要手工构造 `Version:0.9 / StartHTML / EndHTML / StartFragment / EndFragment` 头并计算字节偏移

实测确认，这部分代码量约 200 行，且**两侧都不是现成的**：

| 方案 | macOS `public.html` | Windows `CF_HTML` |
|---|---|---|
| Wails v2/v3 剪贴板 API | 只有纯文本 | 只有纯文本 |
| PySide6 `QMimeData` | 源码级确认 | 源码级确认，会自动生成 CF_HTML 头 |
| Electron `clipboard.write` | 支持 | 支持 |
| Flutter `super_clipboard` | 支持 | 支持，但引入 Rust 构建依赖 |
| Avalonia | 可用 | **坏的**：全库零个 `StartHTML`，Word/Chrome 认不出 |

需求简化后，这些全部不需要。剪贴板退化成「纯文本 + 图片」，`golang.design/x/clipboard` 一个库覆盖两端。

另一个现实约束：`pbcopy` **不能**写 `public.html`（man page 只支持 RTF 和 EPS，实测确认）。所以 macOS 上没有比库更省事的命令行捷径。

## 后果

- 粘贴带格式的报错，格式会丢失，文字完整。定位问题不受影响。
- 想恢复富文本时，剪贴板桥接那 200 行要补回来，参考 `rm4n0s/glutter`（纯 Go CF_HTML 实现）和 `HunterEwok/cbb`（同为加密剪贴板同步工具）。
