# 变更记录

## 未发布 · Phase 2

- 添加短期跨网邀请、端点加密的 SDP 和独立 HTTPS 信令。
- 允许配置信令下发 STUN 和短期 TURN 凭证，延续主机逐次批准。
- Android 会话栏显示实际 WebRTC 路径及可用的网络往返时间。

## 未发布 · Phase 1

- 接入 Windows DXGI/NVENC 到 Android 的局域网 H.264 实时播放。
- 添加一次性邀请、证书固定、主机确认、模拟器测试及主动断开。
- 加入独立批准的局域网键鼠、乱序指针保护和断线释放。
- 更新 Android 连接和控制界面，采用深色磨砂玻璃。Windows 11 可见控制窗口使用系统 Acrylic。

## Phase 0

- 建立工程规则、架构说明、分阶段路线和验证计划。
- 增加 Windows DXGI 桌面采集、H.264 测试片段生成及解码校验，验证 NVIDIA GPU 编码真实桌面。
- 增加 Android 硬件解码验证应用、离线 APK 打包脚本及基础 CI。
- 增加 WebRTC H.264/VP8 同机媒体和数据通道回环。
