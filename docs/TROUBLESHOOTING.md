# 故障排查

- 看不到「开启隐私屏」时，请确认双方都在 0.1.51 或更新版本，已获键鼠权限，并且手机未选「仅观看」。若显示不可用，核对 Windows 10 2004 以上的系统版本、桌面合成、显示器布局和 `Ctrl+Alt+Shift+P` 快捷键占用。等待确认、状态未知或电脑已退出时，请先停止显示敏感内容。被控电脑可以用上方按钮恢复或断开。主动退出后本次会话不允许重新开启。隐私屏不能保证遮住系统界面、硬件叠加或其他置顶窗口。

- 鼠标能动却点不中时，先在普通权限窗口测试。多屏混合缩放时请升级被控 Windows 至 0.1.51。手机侧栏「触屏」点实际位置，「键鼠」点当前光标。状态窗口保持可见，可以拖到空白处，也可关闭停止控制。若只在某个软件、弹窗或覆盖层出现，核对本机能否点击同一位置以及应用是否以管理员权限运行。管理员窗口、锁屏和安全桌面由本机处理。不要关闭 UAC 或提高远控进程权限。

- Windows SDK 或编译器缺失时，用 Visual Studio Installer 确认 C++ 桌面工作负载和 Windows SDK。构建从 x64 开发终端启动。
- DXGI 返回 `0x80070005` 时，在已解锁的交互桌面授权运行测试。切换锁屏和安全桌面时，遵循 Windows 自身的采集限制。
- `encoders` 结果为 0 时，记录显卡、驱动和 Windows 版本，再检查厂家硬件路径。仅设置允许硬件的属性无法确认编码器选型。
- Android SDK 路径不可读时，检查当前会话对 `ANDROID_HOME` 下 `platforms`、`build-tools` 和 `platform-tools` 的权限。Google Maven 无法访问时运行 [离线打包](BUILD_GUIDE.md#android-验证-apk)。
- `adb devices` 为空时，确认 USB 或无线调试已连接并在设备端授权。应用提示硬件解码器不可用时，记录 Android 版本、SoC 和片段规格。
- GitHub 同步前用 `gh auth status` 或 `git credential-manager github list` 探测授权。通过浏览器授权并由凭据管理器保存登录。

## Windows 重打包后出现网络访问提示

Windows 防火墙可能把新路径或重新构建的 `romate-lan-host.exe` 识别为需要确认的程序。确认弹窗对应自己刚启动的 Romate 主机，在可信局域网勾选「专用网络」并点击「允许访问」。本阶段使用局域网，公网或公共网络的入站权限无需开启。防火墙保持启用。随后复用仍有效的两分钟邀请，或重新启动主机获取新邀请。

## Windows 覆盖升级和修复

安装新 MSI 可直接覆盖升级。Windows Installer 使用本机缓存登记卸载旧版本，原下载的 MSI 可以移走。0.1.8 起，同版本 MSI 再运行会修复缺失的程序文件，并重新提供启动选项。安装提示文件被占用时，从托盘选择「退出 Romate」，再点击「重试」。

0.1.7 在本机出现过 MSI 2803 对话框错误。Windows Installer 仍记录安装成功，但入口指向的程序文件缺失。对校验通过的 0.1.7 MSI 运行 `/fvomus` 后，安装器返回 0 且恢复了程序文件。相同测试分别覆盖旧 MSI 移走后的升级和同版本文件修复。 [Windows Installer 错误码](https://learn.microsoft.com/en-us/windows/win32/msi/windows-installer-error-messages)
