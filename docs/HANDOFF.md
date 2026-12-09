# 交接

当前为 Phase 0。状态与硬件环境见 [进度](PROGRESS.md) 和 [性能](PERFORMANCE.md)。[构建指南](BUILD_GUIDE.md) 包含可运行的验证入口。

- `apps/windows-host/main.cpp` 提供 DXGI 和 Media Foundation 软件探针。`nvenc_probe.cpp` 可编码生成纹理和真实桌面帧。继续拆出可持续发送的编码会话接口，接入 WebRTC，并测动态负载下的采集到编码时延。
- `scripts/Build-AndroidProbe.ps1` 可生成调试 APK，API 35 模拟器已验证安装和启动。连接 Android 11+ 真机，安装并打开 Windows 测试片段，记录 MediaCodec 名称、90 帧和实际画面。
- `benchmarks/webrtc/` 已完成浏览器同机媒体和回显测试。下一阶段的重点是局域网双端协商、端侧身份绑定和本机可见授权，之后才接入输入事件。
- 私有 GitHub `origin/main` 已同步。后续按 [协作规范](../CONTRIBUTING.md) 小步提交并检查 CI。
