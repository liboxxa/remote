# Romate

Romate 面向 Android 手机和平板控制 Windows 10/11，目标是高清、低延迟、稳定的局域网和公网远程桌面。当前为 Phase 0 技术验证阶段。

- [进度](docs/PROGRESS.md) · [任务](docs/TASKS.md) · [交接](docs/HANDOFF.md) · [路线](docs/ROADMAP.md)
- [背景](docs/PROJECT_BACKGROUND.md) · [需求](docs/REQUIREMENTS.md) · [架构](docs/ARCHITECTURE.md) · [技术选型](docs/TECH_STACK.md)
- [开发](docs/DEV_GUIDE.md) · [构建](docs/BUILD_GUIDE.md) · [测试](docs/TEST_PLAN.md) · [性能](docs/PERFORMANCE.md) · [排障](docs/TROUBLESHOOTING.md) · [已知问题](docs/KNOWN_ISSUES.md)
- [网络](docs/NETWORK_DESIGN.md) · [媒体](docs/MEDIA_PIPELINE.md) · [协议](docs/PROTOCOL.md) · [API](docs/API.md) · [安全](docs/SECURITY_DESIGN.md)
- [部署](docs/DEPLOYMENT.md) · [成本](docs/SERVER_COST.md) · [依赖](docs/DEPENDENCIES.md) · [架构决策](docs/adr/0001-initial-platforms.md)


## Phase 0 快速启动

- Windows：编译并运行 DXGI 探针，生成 H.264 验证片段。
- Android：用已安装的 SDK 打包硬解探针，在支持 H.264 硬解的 Android 11+ 设备播放该片段。
- WebRTC：运行本地验证页面，观察实际编解码器、连接路径和数据通道回显。

命令、环境要求和验证步骤见 [构建指南](docs/BUILD_GUIDE.md)。各项结果见 [性能与基线](docs/PERFORMANCE.md)。
