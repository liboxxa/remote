# 任务

状态包括 `TODO`、`IN_PROGRESS`、`IMPLEMENTED`、`VERIFIED`、`BLOCKED` 和 `DEFERRED`。

| 优先级 | 任务 | 状态 | 验收或依赖 |
| --- | --- | --- | --- |
| P0 | 仓库文档和本地初始化 | VERIFIED | 实际提交、链接检查 |
| P0 | 私有 GitHub 仓库与 main 同步 | IN_PROGRESS | 已创建私有仓库，待校验远端提交 |
| P0 | Windows DXGI 桌面帧采集 | VERIFIED | Windows 11 交互桌面实际采集 |
| P0 | Windows 软件 H.264 编解码 | VERIFIED | 实测 90 帧，校验尺寸、时间戳和错误路径 |
| P0 | Windows GPU H.264 编码 | IN_PROGRESS | 已实现 MFT 探针，验证可实际编码的硬件路径 |
| P0 | Android 验证 APK | VERIFIED | 离线构建、签名和 manifest 检查 |
| P0 | Android H.264 硬件解码 | IMPLEMENTED | 需真机验证解码器、帧数和画面 |
| P0 | 浏览器内 WebRTC 媒体与数据通道 | VERIFIED | Edge H.264 与 VP8 回环 |
| P0 | Windows 到 Android 局域网媒体、配对及键鼠 | TODO | 两台设备和授权验收 |
| P1 | 基础 CI | IMPLEMENTED | 工作流已配置，待 GitHub 运行 |
| P1 | 公网、弱网、产品功能与发布 | TODO | 见 [路线](ROADMAP.md) |
