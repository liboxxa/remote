# 交接

目前已实现受主机逐次确认的 Windows 到 Android 局域网桌面观看。工作区中用 SDK 离线打包、在隔离的 `RomateLanApi35` 模拟器验证了真实桌面视频、身份核对和主动断开。

- `apps/windows-host/nvenc_probe.cpp` 提供原有诊断和 `--stream`。后者在同一 D3D11 设备上缩放并进行 NVENC 编码，输出帧边界明确的 Annex B 管道。
- `apps/windows-host/lan` 是 Pion 局域网端点。Go 依赖锁在 `go.mod` 和 `go.sum`。应用不默认监听公网，不经中心服务器转发媒体。
- `ControllerActivity` 和 APK 内的 `receiver.js` 提供配对、H.264 播放、帧统计和断开。Android 信令走系统 TLS 并固定证书，网页仅使用包内资源。
- 本地复验使用 `scripts/Test-LanEmulator.py`。构建及启动命令见 [构建指南](BUILD_GUIDE.md)。
- 下一阶段完成有授权的键鼠控制与断线清理。按用户安排用模拟器继续开发，真机性能验收等设备可用后补测。
