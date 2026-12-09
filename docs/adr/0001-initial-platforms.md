# ADR 0001 · 初始平台和协议

状态：接受作为 Phase 0 验证方向。

Windows 采集、颜色转换和编码需要能明确管理 D3D11 纹理及 Media Foundation 生命周期。选 C++20 与 Windows 官方 SDK，减少跨语言绑定成本。Rust 的所有权模型值得保留为独立组件备选。WGC 提供用户选择界面，适合作为有监督连接的采集备选。DXGI 便于收集显示器元数据及验证帧更新。

Android 先用平台 MediaCodec 与 SurfaceView 验证硬件路径。独立 UI 和媒体模块允许后续选择 Kotlin/Compose。选择 WebRTC 以复用已实现的握手、拥塞控制、加密和 NAT 穿透。自建 UDP 的互操作、安全和运维成本高。Go 单体和 Coturn 独立部署，避免信令负载与带宽扩展耦合。

重新评估条件为目标平台的会话兼容性、编解码产能、端到端延迟或依赖分发条件出现实测阻塞。以上选择不确定产品许可证。 [依赖调研](../DEPENDENCIES.md)
