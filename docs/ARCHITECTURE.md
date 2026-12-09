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

现有 Phase 1 实现由 Windows 本地 NVENC 编码进程、Go/Pion 局域网端点和 Android 应用内 WebView 组成。端点间直接发送视频，无中心媒体服务。Android 原生层完成证书固定的 HTTPS 信令，WebView 只执行包内的 WebRTC 接收代码。Windows 按独立批准启用基本键鼠控制。持久设备身份和独立信令继续按阶段推进。

## 界面方向

Android 连接页与会话控件使用深色磨砂玻璃，搭配蓝绿光晕、半透明卡片、细边框与稳定的深色对比。状态用文字标明连接中、仅观看和键鼠控制，断开入口在会话期间持续可见。磨砂用于连接区域和控件，保留远程画面清晰度。Windows 11 控制状态窗口采用可用的系统 Acrylic，其他环境保留原生窗口。后续 Windows 正式界面延续同一材质、配色和权限可见性。
