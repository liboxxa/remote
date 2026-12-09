# 初始技术栈

| 模块 | 选择 | 重新评估条件 |
| --- | --- | --- |
| Windows | C++20、MSVC、CMake、D3D11/DXGI、Media Foundation、WASAPI | DXGI 在目标系统的交互会话可用性不足时比较 Windows Graphics Capture。若硬件 MFT 的实测队列或稳定性不达标，比较 NVENC、QSV 和 AMF。 |
| Android | Java 17 工具链，正式 UI 候选 Kotlin/Compose。验证程序直接用 MediaCodec、SurfaceView | 首版渲染流程与 WebRTC 硬解集成后再确定正式 UI 和 JNI 需求。 |
| 传输 | WebRTC、H.264、Opus、ICE 和 DataChannel | 对延迟、画质、拥塞和互操作做测量，收集证据后再比较 QUIC 或其他方案。 |
| 服务 | Go 模块化单体、HTTPS/WebSocket、PostgreSQL 和独立 Coturn | 实测速率、并发和状态生命周期确定存储规格。出现明确的共享缓存需求后评估 Redis。 |

依据来自 [Microsoft DXGI](https://learn.microsoft.com/en-us/windows/win32/direct3ddxgi/desktop-dup-api)、[Android MediaCodec](https://developer.android.com/reference/android/media/MediaCodec) 和 [RFC 8835](https://www.rfc-editor.org/rfc/rfc8835.html)。版本、许可和成熟项目比较见 [依赖](DEPENDENCIES.md)。
