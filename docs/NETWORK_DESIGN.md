# 网络设计

跨网协商复用同一份已加密消息。Windows 的 ICE 获取、发布、等候和启用重协商租约，以及 Android 的初次 ICE、邀请和应答请求，遇到临时传输故障或 HTTP 408、500、502、503、504 时，在原请求预算内依次等待 250、500 ms，总计最多尝试三次。注册、拒绝、凭据或证书错误、冲突和超限响应不走这条重试路径。取消连接会终止后续尝试。

接收端只在持续解码、健康的 UDP 直连且键鼠生效时请求低播放缓冲。遇到停帧或拥塞后，需要两个不同的健康采样才能恢复。重复和迟到的同流统计不能倒退计数基线。持续五秒解码不足 2 FPS 且丢包至少 5.5% 时，也会请求停帧救援，避免零星新帧不断重置停帧计时。正常静止桌面不触发该条件。

0.1.47 将解码进展和心跳分开处理。心跳恢复而解码仍停滞时继续请求关键帧，输入仍等待新的画面。Windows 和 Android 在手动固定所有档位、等待分辨率切换确认期间也会上报已解码窗口的拥塞。远距离链路起播先试探分辨率，再增加码率和帧率；连续四个窗口的 RTT 接近、丢包和重传少、缓冲较小并且持续解码时，高 RTT 链路也可以升档。

0.1.46 对支持独立调档和分辨率切换的所有连接使用较小的首个关键帧，覆盖低速 Wi-Fi 和 VPN 直连。收到成功解码后的健康反馈才加速升档，出现丢包、重传积压或掉帧则采用原有的保守升档策略。手动设置仍由用户决定。

0.1.45 在候选收集超时时保留已经得到的可用地址，强制中继时仍要求有中继候选。连接选中公网或中继路径后，独立画质会话优先以低码率、低帧率和较小分辨率起播，再按接收统计升档。自动档在持续健康的 4K120 会话可逐级升至 60 和 120 FPS。大视频帧按每组 16 个 RTP 包分批发送，总间隔不超过半帧且最多 8 毫秒。NACK 重传历史增至 4096 包。

## 会话流量统计

安卓和 Windows 主控从 WebRTC 的 ICE 候选对采样双向字节数，Windows 被控端从 Pion 采样。会话期间按候选对累计增量，保留已结束路径的计数。直连只计入本次流量。每经一跳 TURN，将这一跳的入站和出站计入服务器流量估算。重连和切换路径保留本次累计量。 [WebRTC 计数口径](https://w3c.github.io/webrtc-stats/#dom-rtcicecandidatepairstats-bytesreceived)

Windows 被控端结合控制端从自身 ICE 候选看到的服务器估算，覆盖 Pion 只观测到远端 NAT 映射的情况。双端对同一会话的估算取较大值。 [会话协议](PROTOCOL.md)

客户端可见的统计口径为已报告的 WebRTC 数据量，包括媒体与数据通道。服务器估算聚焦 TURN 转发，信令、协议封装和云服务计费口径独立。记录保存在本机，最多 100 条，只保留会话开始时间、流量计数和 Windows 角色。

ICE 评估局域网和可用的 IPv6 直连、STUN UDP 穿透和 TURN 中继。公网测试覆盖 IPv4/IPv6、CGNAT、UDP 受限、TURN UDP 和 TURN TCP/TLS。网络变化测试 ICE Restart 与重新协商。通过候选对统计记录路径、协议、RTT、抖动和流量。

媒体、输入、剪贴板和文件分配在数据平面。鉴权、设备状态、信令和审计保留在控制平面。按候选路径观察实际拥塞和切换结果。 [RFC 8445](https://www.rfc-editor.org/rfc/rfc8445.html) · [RFC 8835](https://www.rfc-editor.org/rfc/rfc8835.html)

局域网端点使用指定私有 IPv4 的 TLS 1.3 单次邀请信令，协商 Pion 与 Android WebView 的主机候选。WebRTC 使用 UDP，数据通道与媒体由端点直接处理。

跨网入口由受信任的 HTTPS 信令转交加密的 SDP。Windows 和 Android 使用相同 ICE 地址及各自的 TURN 凭证。Windows 支持 IPv4/IPv6 UDP 候选，并为直连检查留出时间，再提名中继候选。Android 从视频传输实际选定的候选对读取路径，任一端候选为 relay 时显示「中继」，并在可用时展示候选对网络往返时间。不同 NAT、TURN TCP/TLS 和网络切换仍需集成测试。 [部署](DEPLOYMENT.md)

短暂丢包可在同一个已批准的 WebRTC 连接内恢复。数据通道心跳负责探测会话可用性，屏幕恢复以 Android 解码到新帧为准。链路恢复限时 20 秒。跨网会话在 Android 默认网络地址发生变化或原路径持续不可用时，可通过加密信令执行 ICE Restart。确认失联后约 1.5 秒仍没有心跳时尝试换路。若提供 TURN，原直连路径持续失效后优先尝试中继，混合 UDP/TCP 中继失效后可单独尝试 TCP 或 TLS。中继收集正常结束但无候选时重新尝试所有候选。换路沿用原 PeerConnection 及授权。 [恢复协议](PROTOCOL.md#原会话恢复) · [WebRTC ICE Restart](https://www.w3.org/TR/webrtc/#dom-rtcpeerconnection-setconfiguration)

Android 在直连及预置的 STUN 或 TURN 候选均可用后，保留 350 毫秒收集窗口，再提交本地 SDP。缺少任一所需类型时等待正常收集完成，仍受原场景的超时限制。强制中继恢复时只有中继候选可以提前完成。 [WebRTC 候选收集](https://www.w3.org/TR/webrtc/#rtcicegatheringstate)

默认网络的地址列表刷新时，Android 先检查当前 WebRTC 链路和最近心跳。链路仍健康时继续使用当前候选对。心跳长时间无响应时，Windows 使用可靠会话通道补发探测。两个通道都不可用时暂停输入并继续执行恢复流程。

Android 会话状态从选定的 ICE 候选对读取路径和 RTT。本地候选使用 TURN 时，通过 `relayProtocol` 显示 Android 到中继的 UDP、TCP 或 TLS。仅 Windows 候选使用中继时，Android 显示路径和 RTT。 [ICE 候选统计](https://developer.mozilla.org/en-US/docs/Web/API/RTCIceCandidateStats/relayProtocol)
