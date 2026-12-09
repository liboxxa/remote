# 故障排查

- Windows SDK 或编译器缺失时，用 Visual Studio Installer 确认 C++ 桌面工作负载和 Windows SDK。构建从 x64 开发终端启动。
- DXGI 返回 `0x80070005` 时，在已解锁的交互桌面授权运行测试。切换锁屏和安全桌面时，遵循 Windows 自身的采集限制。
- `encoders` 结果为 0 时，记录显卡、驱动和 Windows 版本，再检查厂家硬件路径。仅设置允许硬件的属性无法确认编码器选型。
- Android SDK 路径不可读时，检查当前会话对 `ANDROID_HOME` 下 `platforms`、`build-tools` 和 `platform-tools` 的权限。Google Maven 无法访问时运行 [离线打包](BUILD_GUIDE.md#android-验证-apk)。
- `adb devices` 为空时，确认 USB 或无线调试已连接并在设备端授权。应用提示硬件解码器不可用时，记录 Android 版本、SoC 和片段规格。
- GitHub 同步前用 `gh auth status` 或 `git credential-manager github list` 探测授权。通过浏览器授权并由凭据管理器保存登录。
