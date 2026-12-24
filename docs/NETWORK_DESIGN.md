# 网络设计

两种控制端共用接收脚本。Windows 打开控制窗口时只预加载内置页面并并行探测解码能力。发起连接后，设备查询和候选配置获取可与 WebView2 初始化重叠。快速重开窗口时，最近十秒仍在退出的浏览器有一个备用数据目录。两个目录都与设备身份和保存授权分开。页面回调须匹配当前连接序号。

跨网协商复用同一轮次和同一份已加密消息。初次 ICE、发布和等候遇到临时网络错误或 HTTP 408、500、502、503、504 时，依次等待 250、500 ms，总计最多三次。ICE 重启时，控制端发布和获取应答共用 12 秒。Windows 重试间隔最多 500 ms，单次交换最多 26 次。Android 暂时失败后等待 250 ms。主机确认已有授权，在 14 秒内取回配置、生成及发布应答。租约申请及续租各有 4 秒限制。注册、拒绝、证书错误、冲突和超限响应不走这条重试路径。取消连接会终止后续尝试。

接收端只在持续解码、健康的 UDP 直连且键鼠生效时请求低播放缓冲。遇到停帧或拥塞后，需要两个不同的健康采样才能恢复。重复和迟到的同流统计不能倒退计数基线。持续五秒解码不足 2 FPS 且丢包至少 5.5% 时，也会请求停帧救援，避免零星新帧不断重置停帧计时。正常静止桌面不触发该条件。

0.1.47 将解码进展和心跳分开处理。心跳恢复而解码仍停滞时继续请求关键帧，输入仍等待新的画面。Windows 和 Android 在手动固定所有档位、等待分辨率切换确认期间也会上报已解码窗口的拥塞。远距离链路起播先试探分辨率，再增加码率和帧率；连续四个窗口的 RTT 接近、丢包和重传少、缓冲较小并且持续解码时，高 RTT 链路也可以升档。

0.1.46 对支持独立调档和分辨率切换的所有连接使用较小的首个关键帧，覆盖低速 Wi-Fi 和 VPN 直连。收到成功解码后的健康反馈才加速升档，出现丢包、重传积压或掉帧则采用原有的保守升档策略。手动设置仍由用户决定。

0.1.45 在候选收集超时时保留已经得到的可用地址，强制中继时仍要求有中继候选。连接选中公网或中继路径后，独立画质会话优先以低码率、低帧率和较小分辨率起播，再按接收统计升档。自动档在持续健康的 4K120 会话可逐级升至 60 和 120 FPS。大视频帧按每组 16 个 RTP 包分批发送，总间隔不超过半帧且最多 8 毫秒。NACK 重传历史增至 4096 包。

## 0.1.53 直连时延与发送节奏

左上角保留选定 ICE 候选对的 `currentRoundTripTime`。Android 诊断另列最近 30 秒同一路径的最低值及每秒视频 NACK。切换候选对、重置统计或间隔超过 3 秒后重建样本。最低值是近期参考值，不能单独推算输入到画面的总耗时。

默认网络为 Wi-Fi 时，Android 在会话进入前台并出画面后通过 `WIFI_MODE_FULL_LOW_LATENCY` 请求降低无线省电等待。切换出 Wi-Fi、暂停或结束会话时释放。使用普通 `WAKE_LOCK` 权限，不持有 CPU 唤醒锁。系统、驱动和接入点决定能否生效，可能增加前台耗电。[Android 低延迟 Wi-Fi](https://source.android.com/docs/core/connect/wifi-low-latency)

获准控制的 UDP 直连沿用低 RTT、低抖动下的快速呈现。较长的直连在 RTT ≤ 250 ms、抖动 ≤ 70 ms、零丢包、每秒 NACK ≤ 2、已知缓冲且解码持续时，也可请求 0–100 ms 的播放范围。已进入此模式且同路径近期最低 RTT ≤ 250 ms 时，容忍 RTT 暂时升到 320 ms，其他条件不变。恢复期间、仅观看和中继保持自适应，压力解除后要求两个不同的健康样本。此范围是给接收器的提示，实际缓冲仍以统计为准。

主机在协商 `transport-cc` 后为音频、视频和重传分配共同的 16 位传输序号，保留最近 4096 个包的序号、发送时间、媒体时间戳和长度。RTCP 反馈须完整覆盖 4 至 512 个包，匹配两秒内的记录。仅使用同帧连续大包的到达间隔，忽略过时、重复、负间隔和时间戳合并导致的不足样本。至少有三个非零间隔且最大间隔超过次大值两倍时，用次大值修正单次停顿。计算时所用时长不低于实际发送时长和 1 ms。取最近五个估值的中位数，大幅升降需额外的分位数佐证。20 秒无有效反馈即失效，ICE 换路时清空，传输序号继续递增。估算使用已有媒体包，不额外发送测速流量。参考 [WebRTC 吞吐量估算](https://webrtc.googlesource.com/src/+/refs/heads/main/modules/congestion_controller/goog_cc/robust_throughput_estimator.cc)。

小帧立即发送。估值低于 45 Mbps 时，大帧按每批 4 至 12 个包发送，单帧主动等待上限 320 ms，断开可取消。缺少估值或高速时沿用原分批策略。视频 RTP 封包为播放延迟和传输序号扩展预留 16 字节，添加两者后的 RTP 报文不超过 1200 字节。[WebRTC 分批发送](https://webrtc.googlesource.com/src/+/refs/heads/main/modules/pacing/g3doc/index.md) · [传输序号反馈格式](https://www.ietf.org/archive/id/draft-holmer-rmcat-transport-wide-cc-extensions-01.html)

## 会话流量统计

安卓和 Windows 主控从 WebRTC 的 ICE 候选对采样双向字节数，Windows 被控端从 Pion 采样。会话期间按候选对累计增量，保留已结束路径的计数。直连只计入本次流量。每经一跳 TURN，将这一跳的入站和出站计入服务器流量估算。重连和切换路径保留本次累计量。 [WebRTC 计数口径](https://w3c.github.io/webrtc-stats/#dom-rtcicecandidatepairstats-bytesreceived)

Windows 被控端结合控制端从自身 ICE 候选看到的服务器估算，覆盖 Pion 只观测到远端 NAT 映射的情况。双端对同一会话的估算取较大值。 [会话协议](PROTOCOL.md)

客户端可见的统计口径为已报告的 WebRTC 数据量，包括媒体与数据通道。服务器估算聚焦 TURN 转发，信令、协议封装和云服务计费口径独立。记录保存在本机，最多 100 条，只保留会话开始时间、流量计数和 Windows 角色。

ICE 评估局域网和可用的 IPv6 直连、STUN UDP 穿透和 TURN 中继。公网测试覆盖 IPv4/IPv6、CGNAT、UDP 受限、TURN UDP 和 TURN TCP/TLS。网络变化测试 ICE Restart 与重新协商。通过候选对统计记录路径、协议、RTT、抖动和流量。

媒体、输入、剪贴板和文件分配在数据平面。鉴权、设备状态、信令和审计保留在控制平面。按候选路径观察实际拥塞和切换结果。 [RFC 8445](https://www.rfc-editor.org/rfc/rfc8445.html) · [RFC 8835](https://www.rfc-editor.org/rfc/rfc8835.html)

局域网端点使用指定私有 IPv4 的 TLS 1.3 单次邀请信令，协商 Pion 与 Android WebView 的主机候选。WebRTC 使用 UDP，数据通道与媒体由端点直接处理。

跨网入口由受信任的 HTTPS 信令转交加密的 SDP。Windows 和 Android 使用相同 ICE 地址及各自的 TURN 凭证。Windows 支持 IPv4/IPv6 UDP 候选，并为直连检查留出时间，再提名中继候选。Android 从视频传输实际选定的候选对读取路径，任一端候选为 relay 时显示「中继」，并在可用时展示候选对网络往返时间。不同 NAT、TURN TCP/TLS 和网络切换仍需集成测试。 [部署](DEPLOYMENT.md)

短暂丢包可在同一个已批准的 WebRTC 连接内恢复。数据通道心跳负责探测会话可用性，屏幕恢复以控制端解码到新帧为准。链路恢复限时 20 秒。确认失联约 1.5 秒后首次换路用全部候选重新检查直连，即使系统没有报告地址变化也会尝试新端口。若本次中断期间已应用这轮应答且仍未恢复，下一轮可限定中继，再尝试 TCP 或 TLS。中继收集结束但无候选时回滚并重试全部候选。恢复解码后重置本轮状态。换路沿用原 PeerConnection 及授权。 [恢复协议](PROTOCOL.md#原会话恢复) · [WebRTC ICE Restart](https://www.w3.org/TR/webrtc/#dom-rtcpeerconnection-setconfiguration)

两端采用一次性交换 SDP。候选收集正常完成即可发送。所需类型齐全时额外保留最多 350 ms 收集其他接口。已有映射但缺中继时等到收集开始后 3 秒。只获得主机地址或已有中继但仍等待 STUN 映射时，保留最多 4.5 秒。没有可用地址则受各自总时限约束并返回失败。控制端只采用可供 Pion 连接的 UDP 候选，TURN 的客户端连接仍可走 TCP 或 TLS。强制中继必须有中继候选。重启时忽略上一代短暂残留的完成状态，没有可用候选且尚未发出提议时可回滚重试。 [WebRTC 候选收集](https://www.w3.org/TR/webrtc/#rtcicegatheringstate)

Windows WAN 端把 Pion 每对候选的 Binding 重试参数从 7 提到 24，以覆盖等待信令及另一端打开 NAT 映射的时间。检查间隔默认 200 ms，实际次数和时长还受触发式检查、收集与提名影响。局域网路径保持原设置。

若 STUN 与 TURN 共用地址，按来源 IP 过滤的 NAT 在 STUN 后就可能允许中继发来的检查。此时 Pion 会把暂存的中继当成新的对端反射候选。为防这种抢选，主机在同一段暂存时间内也暂缓接收来自提议中纯中继 IP 的新候选。任何同时出现在直连候选中的 IP 均放行。每个连接独立记录，新的提议替换旧记录，定时器只解除自己的限制并补入自己的候选。原有单播地址过滤始终生效。[混合 NAT 实测](PERFORMANCE.md#0151-直连与交互实测)

双方都有 UDP 直连候选时，主机生成应答后给直连预留 1.5 秒，再补入控制端提议里的中继候选。这样 Pion 不会在对方收到应答前抢先打开通往 TURN 地址的端口受限 NAT 映射。浏览器通常负责提名。它先应用不含主机中继候选的应答，1.2 秒后用 `addIceCandidate` 补入暂存的中继地址并结束收集。两段等待大部分重叠。保留原始信令身份校验和候选代际检查，旧会话、过期应答和已关闭连接不能继续补入地址。只剩中继时立即使用，超过 32 个待补候选时按原流程协商。两端仍允许本地 TURN 分配与 ICE 检查，实际媒体路径以选中候选对为准。严格 NAT 或网络禁用 UDP 时仍可能需要中继。

依据包括 [RFC 8445 候选优先级](https://www.rfc-editor.org/rfc/rfc8445#section-5.1.2)、[Chromium ICE 选路](https://webrtc.googlesource.com/src/+/refs/heads/main/p2p/base/basic_ice_controller.cc)、[Pion 角色与提名](https://github.com/pion/ice/blob/v4.4.9/selection.go) 和 [WebRTC 候选添加](https://www.w3.org/TR/webrtc/#dom-rtcpeerconnection-addicecandidate)。

Android 默认网络或 Windows 地址列表变化后先检查当前链路及最近心跳。连接仍健康时继续使用当前候选对。八秒内需要换路时优先收集包括直连在内的全部候选。若本地还在等待配置，原路径先恢复了新心跳和持续解码，就取消未发送的重启。候选请求被拒或证书无效时停止新一轮协商，原路径仍可在原有期限内恢复。已发布的轮次不能被新提议覆盖。协议细节见[原会话恢复](PROTOCOL.md#原会话恢复)。

Android 会话状态从选定的 ICE 候选对读取路径和 RTT。本地候选使用 TURN 时，通过 `relayProtocol` 显示 Android 到中继的 UDP、TCP 或 TLS。仅 Windows 候选使用中继时，Android 显示路径和 RTT。 [ICE 候选统计](https://developer.mozilla.org/en-US/docs/Web/API/RTCIceCandidateStats/relayProtocol)
