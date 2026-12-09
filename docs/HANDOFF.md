# 交接

当前为 Phase 0。结论及硬件环境见 [进度](PROGRESS.md) 和 [性能](PERFORMANCE.md)。[构建指南](BUILD_GUIDE.md) 包含三个可运行的验证入口。

- Windows 探针在 `apps/windows-host/main.cpp`。交互桌面上已采样实际 DXGI 帧，MP4 软件编码和解码可重复通过。
- Android 使用 `scripts/Build-AndroidProbe.ps1` 可离线输出 APK。连接 Android 11+ 真机，安装并打开 Windows 测试片段，记录 MediaCodec 名称和 90 帧的画面验证结果。
- `benchmarks/webrtc/` 是浏览器回环。Windows 桌面到 Android、身份绑定和经授权的输入需要继续集成。
- 已通过 GitHub API 建立私有 `romate` 仓库。配置 `origin`，推送并对照远端 `main` 提交哈希。可使用 `gh auth login` 或本机 `git credential-manager github login --browser` 进入授权流程。
