# Romate

Romate 面向 Android 手机和平板控制 Windows 10/11，目标是高清、低延迟、稳定的局域网和公网远程桌面。当前支持经 Windows 主机确认的局域网观看和键鼠控制，跨网邀请、ICE 和 TURN 已进入集成验证。

- [进度](docs/PROGRESS.md) · [任务](docs/TASKS.md) · [交接](docs/HANDOFF.md) · [路线](docs/ROADMAP.md)
- [背景](docs/PROJECT_BACKGROUND.md) · [需求](docs/REQUIREMENTS.md) · [架构](docs/ARCHITECTURE.md) · [技术选型](docs/TECH_STACK.md)
- [开发](docs/DEV_GUIDE.md) · [构建](docs/BUILD_GUIDE.md) · [测试](docs/TEST_PLAN.md) · [性能](docs/PERFORMANCE.md) · [排障](docs/TROUBLESHOOTING.md) · [已知问题](docs/KNOWN_ISSUES.md)
- [网络](docs/NETWORK_DESIGN.md) · [媒体](docs/MEDIA_PIPELINE.md) · [协议](docs/PROTOCOL.md) · [API](docs/API.md) · [安全](docs/SECURITY_DESIGN.md)
- [部署](docs/DEPLOYMENT.md) · [成本](docs/SERVER_COST.md) · [依赖](docs/DEPENDENCIES.md) · [架构决策](docs/adr/0001-initial-platforms.md)


## 快速启动

- 试用者可下载 Windows MSI 和 Android APK。Windows 安装后从开始菜单打开 Romate。 [试用包](docs/BUILD_GUIDE.md#双端试用包)
- Windows 共享窗口：打开 `Romate.exe`，选择连接方式并启动。局域网和跨网邀请可从窗口复制，每次连接在同一个窗口核对与批准。 [图形版构建和运行](docs/BUILD_GUIDE.md#windows-图形被控端)
- 跨网邀请：启动 [HTTPS 信令](docs/DEPLOYMENT.md)，使用同一个 Android 连接页打开主机生成的短期邀请。可启用 [设备绑定](docs/BUILD_GUIDE.md#绑定控制设备)，让两端在重新连接时验证保存的设备身份。
- 已保存设备：首次登录并绑定 Windows，随后从 Android 选择设备。可用已启用的设备密码直接连接，也可申请 Windows 本机批准。应用优先直连，必要时自动使用中继。 [设置方法](docs/BUILD_GUIDE.md#已保存设备密码连接)
- 会话画质默认自动调节。需要手动切换时，在 Android 会话顶部点「画质」。两端设备符合条件时可选择最高 1080p、120 FPS 的高帧率档。 [画质档位](docs/MEDIA_PIPELINE.md#局域网实时路径)
- Windows 采集诊断：编译并运行 DXGI 探针，生成 H.264 验证片段。
- Android 本地解码诊断：在 Android 11+ 真机或模拟器播放验证片段，观察解码器和输出帧数。
- WebRTC：运行本地验证页面，观察实际编解码器、连接路径和数据通道回显。

命令、环境要求和验证步骤见 [构建指南](docs/BUILD_GUIDE.md)。各项结果见 [性能与基线](docs/PERFORMANCE.md)。
