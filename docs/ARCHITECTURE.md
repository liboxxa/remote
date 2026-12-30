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
  M[Android 主动共享] <-->|一次性会合| S
  M -->|画面与可选应用声音| A
  M -->|画面与可选应用声音| C
  M <--> T
```

Phase 0 的 Windows 和 Android 验证程序独立运行。Phase 1 用本机可见授权、身份绑定及局域网 ICE 建立单会话。Phase 2 引入独立信令和中继。编码、会话生命周期和 UI 使用清晰接口，便于各平台替换硬件后端。

- [媒体链路](MEDIA_PIPELINE.md)
- [连接路径](NETWORK_DESIGN.md)
- [权限和密钥](SECURITY_DESIGN.md)

0.1.56 在用户当次明确批准后可以单独启动[管理员窗口输入辅助进程](SECURITY_DESIGN.md#单次管理员窗口协助)。它仅与本机的普通主机交换受限输入、确认和心跳。WebRTC、设备身份、文件、剪贴板、采集与编码仍在普通权限下运行。普通模式不创建此进程。

Windows 本地 NVENC 编码进程和 Go/Pion 端点提供媒体链路。Android WebView 与 Windows WebView2 共用包内的 WebRTC 接收代码。控制端原生层负责 HTTPS 信令、加解密和设备签名。Windows 通过标准输入输出驱动独立的 Go 控制进程，WebView2 只加载包内资源。关闭控制窗口时先发送会话停止消息，随后关闭渲染器。被控端仍按设备密码或本机批准授予键鼠权限。

跨网控制平面支持一次性邀请和可选账号目录。操作员从 Android 注册 Windows 设备，主机用独立凭证发布在线状态并创建会合。设备端身份和登录会话之间保持独立的权限检查。 [账号存储决策](adr/0002-account-directory-storage.md)

## 界面方向

0.1.54 中，设备页、远程协助、收藏和控制中心使用各平台原生控件。Windows 多窗口共用本机偏好，独立持有设备授权、WebView2、输入焦点和流量记录。屏幕墙借用已独立批准的窗口，切到集中观看时关闭控制和剪贴板。Android 系统画中画只观看。没有第二台主机或没有副屏时不创建额外的媒体会话。

同一台主机在同一次批准内至多保留一个正式连接和一个限时预热连接。信令、授权、输入轮次与采集生命周期属于会话。选中路径的控制流、音视频和计量对象在交接时切换。旧连接迟到的数据不能写入新路径。Windows 的分离副屏是主会话内的只读请求通道，按已确认的物理屏名采集，不能增加控制权限。[网络时序](NETWORK_DESIGN.md) · [授权边界](SECURITY_DESIGN.md) · [功能对照](FEATURE_PARITY.md)

Windows 和 Android 统一使用浅灰底、白色内容面与蓝色强调。Windows 主窗口显示本机、共享状态、逐次审批与退出入口，日常只需展开设置时才显示地址和端口。Windows 11 支持时使用系统 Acrylic。Android 首页提供已保存设备入口，并按需提示设备连接密码。WPF 窗口通过继承的标准管道与 Go 主机交换状态和审批，关闭窗口或到达管道 EOF 时收回会话。 [Windows 图形版](BUILD_GUIDE.md#windows-图形被控端) · [Windows Acrylic](https://learn.microsoft.com/en-us/windows/win32/api/dwmapi/ne-dwmapi-dwm_systembackdrop_type)

`-desktop-ui` 在标准输入接收一行 UTF‑8 JSON 设置，首行允许有 UTF‑8 BOM，后续沿用有序的本机操作命令。状态从标准输出按行发送为 JSON。Stderr 用于诊断。 [重定向标准输入的 .NET Framework 实现](https://github.com/microsoft/referencesource/blob/main/System/services/monitoring/system/diagnosticts/Process.cs)

连接诊断在两端就地收集。Windows 使用图形主机已有的授权和会话状态事件，Android 使用现有 WebRTC 统计采样和本机恢复事件。各端最多保留一份结束的会话报告与 12 个最近事件。 [数据范围](SECURITY_DESIGN.md#连接诊断)


## Android 主动共享

手机单独的 `:sharing` 进程由本机界面进入。ShareRoom 管理会合和确认，ShareService 管理系统授权、持续通知、投影和退出，ShareEncoder 在独立线程上把投影送至系统编码器。ShareAudio 仅在双方都同意时启动系统播放捕获。SharePointer 在本次全屏共享由手机另行批准后才显示固定的短暂红圈，不能获取焦点或处理触摸。Windows 与手机共享发送端共用 `internal/icegather` 限制等候不可用候选的时间。JNI 限制会话句柄、ICE 配置、SDP、音频请求和压缩帧的大小或范围。Pion 仅向已经确认的观看者送出画面和本次获准的应用声音。控制端复用 WebView 或 WebView2 的播放、诊断和断开入口，使用独立的只读协商分支。[协议](PROTOCOL.md#手机观看邀请)
