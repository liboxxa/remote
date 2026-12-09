# 依赖与许可证调研

| 项目 | 对 Romate 的参考 | 上游许可 |
| --- | --- | --- |
| [RustDesk](https://github.com/rustdesk/rustdesk) | 设备身份、直连优先和中继分工 | AGPL-3.0 |
| [Sunshine](https://github.com/SunshineStream/Sunshine) | GPU 编码选项和串流主机配置 | GPL-3.0 |
| [Moonlight Android](https://github.com/moonlight-stream/moonlight-android) | Android 低延迟显示、触屏和外设操作 | GPL-3.0 |
| [libwebrtc](https://webrtc.googlesource.com/src/+/refs/heads/main/LICENSE) | 端点媒体、拥塞控制和 ICE/DataChannel | BSD-3-Clause，另查专利声明及传递依赖 |
| [Coturn](https://github.com/coturn/coturn) | 独立 TURN 及凭证和资源限制 | BSD-3-Clause |
| [FFmpeg](https://ffmpeg.org/legal.html) | 诊断和编码后端技术对照 | 构建参数决定 LGPL/GPL 及可分发性 |
| [FreeRDP](https://github.com/FreeRDP/FreeRDP) | RDP 会话能力、互操作性和输入通道设计对照 | Apache-2.0 |
| [Pion WebRTC](https://github.com/pion/webrtc) | Go 端 WebRTC 互操作测试候选 | MIT |

先使用平台能力与浏览器内置 WebRTC 验证。上述项目的代码未引入。集成前记录具体版本和传递依赖。GPL/AGPL、LGPL 的分发或网络服务义务需按实际使用方式审查。宽松许可仍有版权和通知义务。商业发布前另行核查 H.264、HEVC 和 AV1 在目标市场的许可。项目自身的许可由所有者决定。
