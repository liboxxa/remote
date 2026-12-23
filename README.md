# Remote

Remote 支持 Android 手机、平板和 Windows 电脑远程观看及控制 Windows 10/11。设备连接优先通过 ICE 直连，受网络限制时可使用 TURN 中继。试用客户端沿用 Romate 安装和更新标识。

- [进度](docs/PROGRESS.md) · [任务](docs/TASKS.md) · [交接](docs/HANDOFF.md) · [路线](docs/ROADMAP.md)
- [背景](docs/PROJECT_BACKGROUND.md) · [需求](docs/REQUIREMENTS.md) · [架构](docs/ARCHITECTURE.md) · [技术选型](docs/TECH_STACK.md)
- [开发](docs/DEV_GUIDE.md) · [构建](docs/BUILD_GUIDE.md) · [测试](docs/TEST_PLAN.md) · [性能](docs/PERFORMANCE.md) · [排障](docs/TROUBLESHOOTING.md) · [已知问题](docs/KNOWN_ISSUES.md)
- [网络](docs/NETWORK_DESIGN.md) · [媒体](docs/MEDIA_PIPELINE.md) · [协议](docs/PROTOCOL.md) · [API](docs/API.md) · [安全](docs/SECURITY_DESIGN.md)
- [部署](docs/DEPLOYMENT.md) · [成本](docs/SERVER_COST.md) · [依赖](docs/DEPENDENCIES.md) · [架构决策](docs/adr/0001-initial-platforms.md)


## 快速启动

- 公网试用服务已于 2026-12-23 迁移。被控电脑和控制端都需要 0.1.50 或更新版本。旧地址停止服务后，请从发布者取得安装包，在原 Windows 用户和原 Android 设备上覆盖安装，保留应用数据，再次打开并核对设备 ID。[迁移说明](docs/DEPLOYMENT.md#试用服务器迁移)
- 建议控制端和被控端一起更新，重新连接后先试用自动画质、自动帧率和自动分辨率。需要看细字时可把分辨率设为「最高」，保留自动帧率。网络中断时输入会暂停并释放，原授权内恢复后需要新心跳、画面和输入同步。Windows 被控端可随时断开。
- 没有 NVIDIA 显卡时，主机会试用 Windows 注册的硬件 H.264 编码器，再按需使用软件编码。没有可用的桌面复制接口时可用 GDI 采集普通交互桌面。仍需可用的显示器、系统 H.264 编解码组件及接收端 WebView。Windows 控制端使用 WebView2。[兼容性与上限](docs/MEDIA_PIPELINE.md)

- 试用者可下载 Windows MSI 和 Android APK。Windows 安装后从开始菜单打开 Romate。 [试用包](docs/BUILD_GUIDE.md#双端试用包)
- 配置签名更新渠道的构建可在「设置 → 版本与更新」查看当前和最新版本，并下载经校验的新版。 [发布与更新](docs/BUILD_GUIDE.md#签名更新包)
- 试用版 Windows 首次打开会自动登记并上线。首页显示九位设备 ID、随机临时密码、固定密码设置和设备列表。关闭窗口后仍可接收连接，从系统托盘选择「退出 Romate」可结束程序。 [图形版构建和运行](docs/BUILD_GUIDE.md#windows-图形被控端)
- Windows「本机」卡片内容超出窗口时可纵向滚动。键鼠控制默认开启，已保存的关闭设置在升级时继续生效。 [验收](docs/TEST_PLAN.md#windows-本机卡片)
- Windows「本机」可复制当前临时密码或邀请链接。Android 在「设备 ID 或邀请链接」输入框中粘贴链接后点「连接」。首次连接可输入密码，也可申请 Windows 本机批准。 [使用方法](docs/BUILD_GUIDE.md#已保存设备密码连接)
- Android 打开即进入设备列表。Windows 首页顶栏的「控制另一台 Windows」可打开连接窗口，输入对方的九位设备 ID 或粘贴邀请链接。可用临时或固定密码连接，也可点「申请连接」等待对方批准。用固定密码连过的设备可从设备列表直接重连，密码更换后需重新输入。ICE 自动选择直连或中继。 [使用方法](docs/BUILD_GUIDE.md#已保存设备密码连接)
- 在设备列表选择「重命名」可给设备设置本机别名，Android 的入口在设备右侧的「⋯」。可在改名窗口恢复默认名称。 [设备重命名](docs/TEST_PLAN.md#设备重命名)
- 一次性邀请仍可通过两端设置使用。 [跨网部署](docs/DEPLOYMENT.md)
- Android 收到桌面画面后自动全屏。点右上角可调节控制模式、画质、帧率及分辨率。键鼠模式可用虚拟按键、左右键映射和系统键盘。控制端和被控端均支持时，最高可选择 3840×2160、120 FPS。NVIDIA 使用 NVENC，其他显卡优先尝试 Windows 注册的硬件 H.264 编码器，也可使用系统软件编码。实际帧率受显示器、编码、网络和解码吞吐量限制。Windows 控制窗口可在「会话设置」选择画质、帧率和分辨率。高刷平板可在首页设置开启「连接时优先分辨率（最高 60 FPS）」，重连后在侧栏选择「分辨率 → 最高」查看桌面细字。 [画质档位](docs/MEDIA_PIPELINE.md#局域网实时路径)
- Android 单指滑动从当前光标位置继续移动，静止按住 300 毫秒后滑动可拖拽。双指左右滑可平移至放大画面的两侧，上下滑滚动内容，捏合或张开缩放。双指轻点，或单指静止按住 500 毫秒后松开，可触发右键。远程画面上的长按没有振动反馈。连接时收起虚拟键鼠，可从侧栏打开。双击 Windows 编辑框可用 Android 原生键盘直接输入。 [触控手势](docs/TEST_PLAN.md#触控手势)
- 获授权的会话默认进入控制模式，并同步新复制的纯文本。Windows 设置可关闭键鼠或剪贴板授权，Android 侧栏的「控制模式」和「剪贴板」可独立关闭相应功能。 [权限与剪贴板](docs/TEST_PLAN.md#文本剪贴板)
- Android 远程画面在触屏、键鼠和仅观看模式下均显示 Windows 原生光标的形状和实际位置。双端使用 0.1.36 时，光标直接随视频显示；外接鼠标无需按键即可移动它。连接外设弹出临时配对界面时先暂停键鼠和剪贴板，返回会话后继续。 [外接键鼠验收](docs/TEST_PLAN.md#外接鼠标与远端光标)
- Android 会话左上角显示实际画质、直连或中继、帧率和延迟，侧栏「连接诊断」提供更多指标。Windows 的「设置 → 连接诊断」显示本机授权与会话事件。断开后，两端可查看、复制或清除最近一份报告。 [验收](docs/TEST_PLAN.md#连接诊断)
- Android 和 Windows 会话状态显示本次收发流量与服务器中继流量估算。「设置 → 流量记录」显示本机最近 100 个有流量的会话。 [流量统计](docs/NETWORK_DESIGN.md#会话流量统计)
- Windows 有多块可采集的显示器时，可在 Android 会话侧栏点「显示器」切换。获准控制时，Android 显示新画面后才恢复键鼠。 [显示器切换](docs/MEDIA_PIPELINE.md#显示器切换)
- Windows 采集诊断：编译并运行 DXGI 探针，生成 H.264 验证片段。
- Android 本地解码诊断：在 Android 11+ 真机或模拟器播放验证片段，观察解码器和输出帧数。
- WebRTC：运行本地验证页面，观察实际编解码器、连接路径和数据通道回显。

命令、环境要求和验证步骤见 [构建指南](docs/BUILD_GUIDE.md)。各项结果见 [性能与基线](docs/PERFORMANCE.md)。
