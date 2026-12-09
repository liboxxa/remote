# 系统架构

```mermaid
flowchart LR
  A[Android 控制端] <-->|WebRTC 媒体和数据通道| W[Windows 被控端]
  A <-->|认证与信令| S[Go 控制平面]
  W <-->|设备状态与信令| S
  A <-->|直连不足时转发加密流量| T[Coturn]
  W <--> T
```

Phase 0 的 Windows 和 Android 验证程序独立运行。Phase 1 用本机可见授权、身份绑定及局域网 ICE 建立单会话。Phase 2 引入独立信令和中继。编码、会话生命周期和 UI 使用清晰接口，便于各平台替换硬件后端。

- [媒体链路](MEDIA_PIPELINE.md)
- [连接路径](NETWORK_DESIGN.md)
- [权限和密钥](SECURITY_DESIGN.md)

现有 Phase 1 实现由 Windows 本地 NVENC 编码进程、Go/Pion 局域网端点和 Android 应用内 WebView 组成。端点间直接发送视频，无中心媒体服务。Android 原生层完成证书固定的 HTTPS 信令，WebView 只执行包内的 WebRTC 接收代码。持久设备身份、远程输入和独立信令继续按阶段推进。
