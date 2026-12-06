# 0001 技术栈选型

- 状态：已接受
- 日期：2026-12-06

## 背景

需求是一个局域网内的多节点消息工具：Windows 测试机上把报错文字、截图、文件发给 Mac 开发机。硬约束有三个：

1. 输入框要能像社交软件那样把文字、emoji、图片混在一起。
2. 富文本（哪怕降级）要能进系统剪贴板。
3. 不能臃肿——安装包小、不装运行时、依赖少。

## 决策

**Go 1.26 + Wails v3 + 纯 HTML/CSS/JS 前端。**

## 理由

### 为什么不是原生 GUI 框架

调研了所有主流跨平台原生方案，**没有一个提供可用的富文本编辑器**：

| 框架 | 富文本编辑器 | 中文 IME |
|---|---|---|
| GPUI (Rust) | 无。只给 `EntityInputHandler` 低层接口，光标、选区、撤销、IME 全要自己实现 | 有，但自己接 |
| egui / Iced / Slint | 无。egui 的富文本只能显示不能编辑 | 弱 |
| Avalonia (C#) | 免费版没有。`RichTextEditor` 是 Avalonia Pro 付费功能 | 原生 |
| Fyne (Go) | 无。可编辑富文本的 issue 从 2018 年开到现在 | 有问题 |
| Qt / PySide6 | 有（`QTextEdit`），但 PySide6 冻结产物 40–80MB | 原生，最稳 |
| Flutter | `flutter_quill` 有未修复的数据损坏 bug | 有已知 bug |

Flutter 的 `flutter_quill` issue #2503 正好命中本项目场景：**IME 输入中文后紧跟的内嵌图片会被替换成字面量 `"obj"`**。子代理读 11.6.0 源码确认修复未合入，且 `embed-images` 开关根本不存在。

### 为什么是 WebView 而不是自绘

「文字 + emoji + 图片混排」在浏览器里是免费的：`contenteditable` 或 `<textarea>` 自带 IME、撤销、选区、粘贴图片、系统 emoji 选择器。自己实现这些是整个项目最大的一块工作量。

WebView 运行时由操作系统提供（macOS 的 WKWebView、Windows 的 WebView2），不增加安装负担。Windows 10 受管设备可能缺 WebView2——这是唯一的真实风险，用 NSIS 安装包内置的 1.7MB 引导程序兜底。

### 为什么是 Go 而不是 TypeScript/Electron

Electron 是唯一有官方文档保证两端 HTML 剪贴板的方案，但分发包 150MB、常驻内存 100–200MB。它是「臃肿」的字面含义，直接排除。

Go 的优势是交叉编译：从 macOS 直接产出 Windows 二进制，`CGO_ENABLED=0` 就能构建，不需要在 Windows 上装工具链。

### 为什么前端不引入构建步骤

需求简化到「文字 + emoji + 图片」之后，`textarea` 就够用了。原生控件的 IME 和撤销比自建编辑器可靠得多。前端是零依赖的静态文件，`go:embed` 进二进制。

ProseMirror / TipTap 那一套是留给「需要真正的富文本」时的升级路径，现在引入属于过度设计。

## 后果

- 前端在系统 WebView 里跑，样式受浏览器约束。
- Windows 需要 WebView2。
- 想升级到真富文本时，前端要引入编辑器库，后端的消息模型要从「文本 + token」改成带样式的段落。
