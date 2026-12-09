# 网络设计

ICE 评估局域网和可用的 IPv6 直连、STUN UDP 穿透和 TURN 中继。公网测试覆盖 IPv4/IPv6、CGNAT、UDP 受限、TURN UDP 和 TURN TCP/TLS。网络变化测试 ICE Restart 与重新协商。通过候选对统计记录路径、协议、RTT、抖动和流量。

媒体、输入、剪贴板和文件分配在数据平面。鉴权、设备状态、信令和审计保留在控制平面。按候选路径观察实际拥塞和切换结果。 [RFC 8445](https://www.rfc-editor.org/rfc/rfc8445.html) · [RFC 8835](https://www.rfc-editor.org/rfc/rfc8835.html)

现有局域网端点使用指定私有 IPv4 的 TLS 1.3 单次邀请信令，协商 Pion 与 Android WebView 的主机候选。WebRTC 使用 UDP，数据通道与媒体由端点直接处理。暂未配置 STUN 或 TURN。公网部署和企业网络条件待 Phase 2 验证。
