# 系统架构

```mermaid
flowchart LR
  A[Android 控制端] <-->|WebRTC 媒体和数据通道| W[Windows 被控端]
  C[Windows 控制端] <-->|WebRTC 媒体和数据通道| W
  A <-->|认证与信令| S[Go 控制平面]
  C <-->|认证与信令| S
  W <-->|设备状态与信令| S
  S -->|账号和设备登记| D[本地 bbolt]
  A <-->|直连不足时转发加密流量| T[Coturn]
  C <--> T
  W <--> T
```

Phase 0 的 Windows 和 Android 验证程序独立运行。Phase 1 用本机可见授权、身份绑定及局域网 ICE 建立单会话。Phase 2 引入独立信令和中继。编码、会话生命周期和 UI 使用清晰接口，便于各平台替换硬件后端。

- [媒体链路](MEDIA_PIPELINE.md)
- [连接路径](NETWORK_DESIGN.md)
- [权限和密钥](SECURITY_DESIGN.md)

Windows 本地 NVENC 编码进程和 Go/Pion 端点提供媒体链路。Android WebView 与 Windows WebView2 共用包内的 WebRTC 接收代码。控制端原生层负责 HTTPS 信令、加解密和设备签名。Windows 通过标准输入输出驱动独立的 Go 控制进程，WebView2 只加载包内资源。关闭控制窗口时先发送会话停止消息，随后关闭渲染器。被控端仍按设备密码或本机批准授予键鼠权限。

跨网控制平面支持一次性邀请和可选账号目录。操作员从 Android 注册 Windows 设备，主机用独立凭证发布在线状态并创建会合。设备端身份和登录会话之间保持独立的权限检查。 [账号存储决策](adr/0002-account-directory-storage.md)

## 界面方向

Windows 和 Android 统一使用浅灰底、白色内容面与蓝色强调。Windows 主窗口显示本机、共享状态、逐次审批与退出入口，日常只需展开设置时才显示地址和端口。Windows 11 支持时使用系统 Acrylic。Android 首页提供已保存设备入口，并按需提示设备连接密码。WPF 窗口通过继承的标准管道与 Go 主机交换状态和审批，关闭窗口或到达管道 EOF 时收回会话。 [Windows 图形版](BUILD_GUIDE.md#windows-图形被控端) · [Windows Acrylic](https://learn.microsoft.com/en-us/windows/win32/api/dwmapi/ne-dwmapi-dwm_systembackdrop_type)

`-desktop-ui` 在标准输入接收一行 UTF‑8 JSON 设置，首行允许有 UTF‑8 BOM，后续沿用有序的本机操作命令。状态从标准输出按行发送为 JSON。Stderr 用于诊断。 [重定向标准输入的 .NET Framework 实现](https://github.com/microsoft/referencesource/blob/main/System/services/monitoring/system/diagnosticts/Process.cs)

连接诊断在两端就地收集。Windows 使用图形主机已有的授权和会话状态事件，Android 使用现有 WebRTC 统计采样和本机恢复事件。各端最多保留一份结束的会话报告与 12 个最近事件。 [数据范围](SECURITY_DESIGN.md#连接诊断)
