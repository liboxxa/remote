# 依赖与许可证调研

0.1.54 的纠错使用已固定的 Pion interceptor v0.1.51 内 `pkg/flexfec`，数据通道缓冲行为对照既有 SCTP v1.12.1。二者沿用 Pion 的 MIT 许可，版本见 `go.mod` 和 `go.sum`。Windows 预览由系统 GDI 与 Go 标准库 JPEG 实现。快捷键、唤醒和隐私图沿用 WPF、系统网络及 DPAPI。没有增加需要随安装包分发的第三方驱动或付费 SDK。

Android 主动共享由系统 MediaProjection、MediaCodec、Go 的 `c-shared` 输出和 Android NDK 28.2.13676358 构建。包含 Pion WebRTC v4.2.29、interceptor v0.1.51、STUN v4.0.1 等已锁定的 MIT 组件。构建时按实际 `go list -deps` 记录模块版本与许可证，并附 Go 的 BSD 许可和 NDK 工具链声明，随 APK 放在 `assets/android-share-notices.txt`。Android 的构建副本用本地 `share/interfaces` 对接 bionic 公开的 `getifaddrs`，替换仅在 Android 使用的 `wlynxg/anet` 接口查询。不调用 Go 内部 zoneCache，不关闭链接器保护，不改变 Windows 和信令服务的依赖图。[Android 16 KiB 页](https://developer.android.com/guide/practices/page-sizes) · [投影生命周期](https://developer.android.com/media/grow/media-projection)

[REA](https://github.com/morluto/rea.git) 只在本机研究目录使用。研究环境、参考客户端、专有资源、日志及原始反汇编均不随包分发。版本、证据范围和公开资料见[观察记录](UU_STUDY.md)。

0.1.51 的虚拟双 NAT 测试直接使用已锁定的 [Pion Transport v5.1.5](https://github.com/pion/transport/tree/v5.1.5/vnet)（MIT）。只调整 `go.mod` 的直接依赖归类，依赖版本与 `go.sum` 不变。

| 项目 | 对 Romate 的参考 | 上游许可 |
| --- | --- | --- |
| [RustDesk](https://github.com/rustdesk/rustdesk) | 设备身份、直连优先和中继分工 | AGPL-3.0 |
| [Sunshine](https://github.com/SunshineStream/Sunshine) | GPU 编码选项和串流主机配置 | GPL-3.0 |
| [Moonlight Android](https://github.com/moonlight-stream/moonlight-android) | Android 低延迟显示、触屏和外设操作 | GPL-3.0 |
| [libwebrtc](https://webrtc.googlesource.com/src/+/refs/heads/main/LICENSE) | 端点媒体、拥塞控制和 ICE/DataChannel | BSD-3-Clause，另查专利声明及传递依赖 |
| [Coturn](https://github.com/coturn/coturn) | 独立 TURN 及凭证和资源限制 | BSD-3-Clause |
| [FFmpeg](https://ffmpeg.org/legal.html) | 诊断和编码后端技术对照 | 构建参数决定 LGPL/GPL 及可分发性 |
| [FreeRDP](https://github.com/FreeRDP/FreeRDP) | RDP 会话能力、互操作性和输入通道设计对照 | Apache-2.0 |
| [Pion WebRTC](https://github.com/pion/webrtc) | Go 端 WebRTC 互操作测试候选 | MIT |

先使用平台能力与浏览器内置 WebRTC 验证。上述项目的代码未引入。硬件探针可选使用 [NVENC API 头文件](https://github.com/FFmpeg/nv-codec-headers/tree/n12.2.72.0)，固定版本为 `n12.2.72.0`。该头文件采用 MIT 许可，构建脚本校验 SHA-256 并保留原版权声明。运行时使用操作系统上已安装的 NVIDIA 驱动库。集成前记录具体版本和传递依赖。GPL/AGPL、LGPL 的分发或网络服务义务需按实际使用方式审查。宽松许可仍有版权和通知义务。商业发布前另行核查 H.264、HEVC 和 AV1 在目标市场的许可。项目自身的许可由所有者决定。

Windows 主机使用 [Pion WebRTC v4.2.29](https://github.com/pion/webrtc/releases/tag/v4.2.29)（MIT），信令集成测试使用 [Pion TURN v5.1.3](https://github.com/pion/turn/releases/tag/v5.1.3)（MIT）。通过根目录的 `go.sum` 校验依赖。Android 初期使用系统 WebView 提供 WebRTC，应用内没有捆绑第三方 JavaScript 库。

Windows 控制端使用 Microsoft WebView2 SDK `1.0.3856.49`。构建脚本固定 NuGet 包散列，安装包包含 x64 加载器、WPF 和 Core 组件，以及上游许可证。实际渲染和 WebRTC 由系统的 Evergreen WebView2 运行时提供。 [WebView2 WPF](https://learn.microsoft.com/en-us/microsoft-edge/webview2/reference/wpf/) · [NuGet](https://www.nuget.org/packages/Microsoft.Web.WebView2/1.0.3856.49)

主机直接使用现有的 Pion RTCP v1.2.20（MIT）解析视频反馈，版本及校验值沿用原依赖。 [Pion RTCP](https://github.com/pion/rtcp/tree/v1.2.20)

主机直接引用 [Pion ICE v4.4.9](https://github.com/pion/ice/tree/v4.4.9)（MIT）识别候选对暂时丢失。该模块由间接依赖改为直接依赖，沿用原版本和散列。GDI、D3D11 和 Media Foundation 均使用 Windows 系统接口。

本轮查阅了 [Queqiao 项目说明](https://github.com/GuoWQ222/Queqiao/tree/d5e20b7a42097c64937d5aac4be38d992e9d7fbf)，用于对照远程桌面的连接和编解码方案。上游保留所有权利，未引入其源码、资源或二进制文件。

可选账号目录使用 [bbolt v1.4.3](https://github.com/etcd-io/bbolt/tree/v1.4.3)（MIT）持久化账号与设备。密码校验使用现有 [golang.org/x/crypto v0.48.0](https://pkg.go.dev/golang.org/x/crypto@v0.48.0/argon2)（BSD-3-Clause）的 Argon2id。

Windows 音频采集静态链接 libopus 1.6。CMake 校验上游源码归档的 SHA-256。Windows 制品附带 `libopus-COPYING.txt`，保留上游的三条款 BSD 许可证及专利许可声明。 [版本和校验值](https://github.com/xiph/opus/blob/main/releases.sha2) · [Opus 许可证](https://opus-codec.org/license/)

Windows MSI 用 WiX Toolset 5.0.2（MS-RL）构建。脚本从 NuGet 获取固定包，核对固定 SHA-256 后再运行。WiX 和打包所用的 .NET 运行时属于构建依赖。 [WiX 发布](https://github.com/wixtoolset/wix/releases/tag/v5.0.2) · [许可证](https://github.com/wixtoolset/wix/blob/v5.0.2/LICENSE.TXT)

独立公网试用中继使用 Coturn 4.18.0-r0（BSD-3-Clause）。Compose 按发行镜像摘要固定版本。无容器运行时部署使用相同镜像的 Linux amd64 根目录，安装时按归档 SHA-256 校验。客户端安装包不包含 Coturn。 [部署配置](../infra/deploy/compose.yml) · [Coturn 许可证](https://github.com/coturn/coturn/blob/master/LICENSE)

Windows 被控端使用 [golang.org/x/net v0.50.0](https://pkg.go.dev/golang.org/x/net@v0.50.0/proxy) 的 SOCKS5 客户端和 Go 标准库的 HTTP CONNECT。本次将原有间接依赖改为直接依赖，版本和校验值不变，许可为 BSD-3-Clause。代理只在用户本地选择后启用。
