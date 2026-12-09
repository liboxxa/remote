# 协议设计

## Phase 1 局域网画面会话

Windows 主机在显式指定的私有 IPv4 或回环地址上开启一次会话。主机即时生成 P-256 TLS 证书和 256 位随机邀请令牌。邀请格式为 `romate1 <IPv4:端口> <base64url令牌> <证书DER的SHA256>`，经可信渠道交给 Android。

Android 校验会话证书指纹、有时效的证书及 IP 主机名，经 TLS POST `/v1/offer`。请求头使用 `Authorization: Bearer <令牌>`，JSON 为 `{"version":1,"sdp":"..."}`。主机核对令牌有效期和单次兑换。双方展示 offer SDP 的 SHA-256 前 4 字节，用户在 Windows 输入 `allow <核对码>` 后主机才返回相同结构的 SDP answer。

媒体使用 H.264 Constrained Baseline Level 3.1，RTP 90000 Hz，WebRTC DTLS-SRTP 和局域网 UDP ICE。在远端打开可靠有序的 `romate-session/1` 数据通道前，Windows 编码进程保持停用。该通道接受文本 `stop`，客户端可主动终止会话。主机可输入 `stop` 或按 Ctrl+C，ICE 断开、协商超时和前后台切换也会终止当前会话。

## Windows 编码进程管道

标准输出最前为四字节 ASCII `RMA1`，随后为两个无符号 32 位小端尺寸。宽高使用偶数，最大 1280×720，并保持原始桌面宽高比。之后每个访问单元为无符号 32 位小端码流长度及 Annex B H.264 字节，长度限制为 1 MiB。当前样本节拍为每秒 30 帧，最多每 60 帧插入带 SPS/PPS 的 IDR。管道仅存在于 Windows 进程之间。

## 待开发

键鼠通道将单独授予控制权限。关键输入使用可靠有序通道，指针移动使用允许丢弃过期消息的通道。状态输入应在断开与会话权限撤销时释放。
