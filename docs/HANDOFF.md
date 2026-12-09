# 交接

当前版本能通过经 Windows 逐次确认的局域网会话，在 Android 观看真实桌面，并在单独授权后输入键鼠。API 35 的 `RomateLanApi35` 模拟器已覆盖关键路径。

- `apps/windows-host/lan/session.go` 管理媒体和数据通道。`input.go` 校验输入、限制速率、处理指针顺序并跟踪按下状态。`input_windows.go` 使用普通交互桌面的 Win32 SendInput 和可关闭的状态窗口。
- `ControllerActivity`、`SessionAppearance` 与 `desktop-input.js` 提供 Android 连接页、磨砂会话工具、触屏和键盘输入。Android 原生层负责 TLS 固定，网页加载包内资源。
- 使用 `scripts/Test-LanEmulator.py --desktop` 验证仅观看。追加 `--control` 验证鼠标、键盘文本及模拟器应用意外结束。脚本启动专用 Windows 文本框核对输入。
- Windows 重打包或路径改变后若出现网络访问弹窗，核对 Romate 主机路径并允许专用网络，详见 [排障](TROUBLESHOOTING.md)。
- `cmd/romate-signaling` 提供 TLS 会合服务，`internal/rendezvous` 保存 Go 协议实现。Windows `wan.go` 和 Android `WanOffer` 处理跨网邀请。使用 `--signal` 复测本机 HTTPS 连接，使用根目录的 `go test ./...` 检查鉴权、加密和强制 TURN 中继。
- Windows `device.go` 和 Android `DeviceProof` 管理本地持久身份。测试脚本在 `--signal` 模式支持 `--device-dir`、`--pair-device` 和 `--expect-revoked`。完成首次绑定、两端应用重启后重连、Windows 撤销后拒绝的模拟器验证。
- `-accounts-db` 启用账号和设备目录。Android 账号页通过 HTTPS 注册和登录，Windows 以独立设备凭证发布在线状态并注册会合。设备目录尚未承担连接邀请的分发。 [构建指南](BUILD_GUIDE.md) · [部署](DEPLOYMENT.md)
- 真机测试按用户安排后置，继续完成目录发起连接、会话恢复及跨实际公网的直连和中继测试。
