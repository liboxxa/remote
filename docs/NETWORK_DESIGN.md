# 网络设计

ICE 评估局域网和可用的 IPv6 直连、STUN UDP 穿透和 TURN 中继。公网测试覆盖 IPv4/IPv6、CGNAT、UDP 受限、TURN UDP 和 TURN TCP/TLS。网络变化测试 ICE Restart 与重新协商。通过候选对统计记录路径、协议、RTT、抖动和流量。

媒体、输入、剪贴板和文件分配在数据平面。鉴权、设备状态、信令和审计保留在控制平面。按候选路径观察实际拥塞和切换结果。 [RFC 8445](https://www.rfc-editor.org/rfc/rfc8445.html) · [RFC 8835](https://www.rfc-editor.org/rfc/rfc8835.html)

局域网端点使用指定私有 IPv4 的 TLS 1.3 单次邀请信令，协商 Pion 与 Android WebView 的主机候选。WebRTC 使用 UDP，数据通道与媒体由端点直接处理。

跨网入口由受信任的 HTTPS 信令转交加密的 SDP。Windows 和 Android 使用相同 ICE 地址及各自的 TURN 凭证。Windows 支持 IPv4/IPv6 UDP 候选，并为直连检查留出时间，再提名中继候选。Android 从视频传输实际选定的候选对读取路径，任一端候选为 relay 时显示「中继」，并在可用时展示候选对网络往返时间。不同 NAT、TURN TCP/TLS 和网络切换仍需集成测试。 [部署](DEPLOYMENT.md)

短暂丢包可在同一个已批准的 WebRTC 连接内恢复。数据通道心跳负责探测会话可用性，屏幕恢复以 Android 解码到新帧为准。链路恢复限时 20 秒。跨网会话在 Android 默认网络地址发生变化或原路径持续不可用时，可通过加密信令执行 ICE Restart。确认失联后约 1.5 秒仍没有心跳时尝试换路。若提供 TURN，原直连路径持续失效后优先尝试中继，混合 UDP/TCP 中继失效后可单独尝试 TCP 或 TLS。中继收集正常结束但无候选时重新尝试所有候选。换路沿用原 PeerConnection 及授权。 [恢复协议](PROTOCOL.md#原会话恢复) · [WebRTC ICE Restart](https://www.w3.org/TR/webrtc/#dom-rtcpeerconnection-setconfiguration)

Android 在直连及预置的 STUN 或 TURN 候选均可用后，保留 350 毫秒收集窗口，再提交本地 SDP。缺少任一所需类型时等待正常收集完成，仍受原场景的超时限制。强制中继恢复时只有中继候选可以提前完成。 [WebRTC 候选收集](https://www.w3.org/TR/webrtc/#rtcicegatheringstate)

默认网络的地址列表刷新时，Android 先检查当前 WebRTC 链路和最近心跳。链路仍健康时继续使用当前候选对。心跳长时间无响应时，Windows 使用可靠会话通道补发探测。两个通道都不可用时暂停输入并继续执行恢复流程。

Android 会话状态从选定的 ICE 候选对读取路径和 RTT。本地候选使用 TURN 时，通过 `relayProtocol` 显示 Android 到中继的 UDP、TCP 或 TLS。仅 Windows 候选使用中继时，Android 显示路径和 RTT。 [ICE 候选统计](https://developer.mozilla.org/en-US/docs/Web/API/RTCIceCandidateStats/relayProtocol)
