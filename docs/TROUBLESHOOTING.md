# 故障排查

- Windows SDK 或编译器缺失时，用 Visual Studio Installer 确认 C++ 桌面工作负载和 Windows SDK。构建从 x64 开发终端启动。
- Android SDK 指向不可读位置时，确认当前执行会话对 `ANDROID_HOME` 下 `platforms`、`build-tools` 和 `platform-tools` 的权限。
- GitHub 同步前用 `gh auth status` 或 `git credential-manager github list` 核实授权。使用 GitHub 授权流程，凭证保留在凭据管理器。
