# 已知限制

- 当前实现由分项技术验证程序组成。Windows 到 Android 的实时远程控制、独立信令和中继、安装更新功能仍待开发。
- Windows 11 交互会话可以采集 DXGI。受限终端执行桌面复制返回 `0x80070005`。NVENC 桌面模式当前要求所选 NVIDIA 适配器拥有主显示器。
- 本机 Media Foundation 的硬件 H.264 候选数为 0。该机器的 NVIDIA 编码能力已通过独立 NVENC 路径验证。Intel 与 AMD 编码兼容性待测。
- Android SDK 离线 APK 构建及模拟器冷启动已验证。本环境 Gradle 无法解析 AGP 8.11.1，ADB 暂无可用 Android 真机。
