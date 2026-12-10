# 协议设计

## Phase 1 局域网画面会话

Windows 主机在显式指定的私有 IPv4 或回环地址上开启一次会话。主机即时生成 P-256 TLS 证书和 256 位随机邀请令牌。邀请格式为 `romate1 <IPv4:端口> <base64url令牌> <证书DER的SHA256>`，经可信渠道交给 Android。

Android 校验会话证书指纹、有时效的证书及 IP 主机名，经 TLS POST `/v1/offer`。请求头使用 `Authorization: Bearer <令牌>`，JSON 为 `{"version":1,"sdp":"..."}`。主机核对令牌有效期和单次兑换。双方展示 offer SDP 的 SHA-256 前 4 字节，用户在 Windows 输入 `allow <核对码>` 后主机才返回相同结构的 SDP answer。

媒体使用 H.264 Constrained Baseline，RTP 90000 Hz，WebRTC DTLS-SRTP 和局域网 UDP ICE。在远端打开可靠有序的 `romate-session/1` 数据通道前，Windows 编码进程保持停用。该通道接受文本 `stop`，客户端可主动终止会话。主机可输入 `stop` 或按 Ctrl+C，连接失败、协商超时和 Android 退至后台也会结束当前会话。

## Windows 编码进程管道

标准输出以四字节 ASCII `RMA1` 至 `RMA7` 开头，随后为两个 32 位无符号小端尺寸。宽高为偶数，保留原始比例。普通管道上限为 1280×720。每个访问单元包含 32 位无符号小端码流长度、在 `RMA2` 及更新版本中出现的 32 位无符号小端生效帧率档位，以及至多 1 MiB 的 Annex B H.264 字节。主机写入 ASCII `0`、`1`、`2` 请求 15、24、30 FPS。`RMA1` 保留 30 FPS 样本节拍。编码进程约每两秒插入带 SPS/PPS 的 IDR，换档也请求 IDR。管道仅存在于 Windows 进程之间。

当控制端的 H.264 视频 offer 在 `recvonly` 媒体轨上为 `42e01f` 声明 `max-recv-level=e033`、`level-asymmetry-allowed=1` 和 `packetization-mode=1` 时，主机可用 `ROMATE_VIDEO_HFR=1` 请求高刷新率管道。编码端在自身能力符合条件时回报 `RMA3`，采用 Level 5.1 并允许最高 1920×1080，以及额外命令 `3` 对应 120 FPS。 [RFC 6184](https://www.rfc-editor.org/rfc/rfc6184.html#section-8.2.2)

支持 1080p60 的接收端另外声明会话属性 `a=x-romate-quality:4`，H.264 的 `max-recv-level` 使用 `e02a` 或 `e033`。主机用 `ROMATE_VIDEO_FHD=1` 请求该档。编码器确认能力后回报 `RMA4`，在尺寸后追加 32 位无符号小端能力掩码。最低位表示支持 60 FPS 的命令 `4`，次低位表示还支持 120 FPS 的命令 `3`。同时支持两档时用 Level 5.1，仅支持 60 FPS 时用 Level 4.2。尺寸上限均为 1920×1080。 [RFC 6184](https://www.rfc-editor.org/rfc/rfc6184.html#section-8.2.2)

H.264 SDP 协商支持 `nack pli`。Windows 接收与当前发送轨 SSRC 匹配的 PLI，将请求合并并限至每秒一次。运行 `RMA2` 及更新版本的主机向标准输入写入 ASCII `i`，编码器随下一帧输出 IDR、SPS 和 PPS。 [RFC 4585](https://www.rfc-editor.org/rfc/rfc4585.html#section-6.3.1)

主机通过 `ROMATE_VIDEO_IDLE=1` 开启桌面采集的 `RMA5`。尺寸字段之后带与 `RMA4` 格式相同的 32 位能力掩码，可为零。每个访问单元在生效档位之后增加 32 位无符号小端字段，表示距上一个样本超出其档位周期的额外微秒数，上限 10 秒。常规帧间隔填零。主机将额外时间加到本帧的 90 kHz RTP 时间戳。命令 `s` 允许静止时降帧，命令 `v` 恢复固定节拍。 [RTP 时间戳](https://www.rfc-editor.org/rfc/rfc3550.html#section-5.1)

接收端声明 `a=x-romate-video-settings:1` 时，主机通过 `ROMATE_VIDEO_SETTINGS=1` 请求 `RMA6`。它在 `RMA5` 的间隔后追加 32 位无符号小端码率档位。主机用 `A` 至 `E` 设置码率档 `0` 至 `4`，用 `F` 至 `J` 设置帧率档 `0` 至 `4`。码率目标分别为 1.0、2.2、4.0、14、8 Mbps，帧率目标分别为 15、24、30、120、60 FPS。档位的设备能力限制保持一致。

## 会话内画质

Windows 从编码进程读到 `RMA2` 及更新版本的帧后，通过可靠有序的 `romate-session/1` 发送 `quality/<模式>/<生效档位>`。模式为自动 `a` 或手动 `0` 至 `2`。协商额外档位时，状态后缀为 `/3`、`/4` 或 `/34`，同时接受对应手动档。Android 用 `quality/set/<模式>` 选择画质。Windows 回报模式和编码器当前有效档位。

`RMA6` 使用 `quality/settings/<画质>/<帧率>` 分别提交码率与帧率设置，主机回报 `quality/settings/<画质>/<帧率>/<生效码率档>/<生效帧率档>/<额外档位>`。两个设置均支持 `a`，只将网络和解码反馈应用于自动项。帧率为自动时允许静止降帧。额外档位字段可以为空。

`a=x-romate-resolution:1` 声明接收端支持动态分辨率与新画面呈现确认。编码器也支持时以 `RMA7` 输出，在 `RMA6` 每帧码率档后依次追加三个 32 位无符号小端字段，分别为分辨率档、宽度和高度。流头保留最高尺寸。`K`、`L`、`M` 分别选择最高尺寸的 1/2、2/3 和原档，宽高向下取偶数。Go 逐帧验证尺寸。接收端用 `quality/resolution/<a|0|1|2>` 选择自动或手动档，主机以 `quality/resolution/<选择>/<生效档>/<宽>/<高>` 回报实际状态，编码器无法调节时回报 `quality/resolution/off`。

切换编码分辨率保留显示器和视频轨。Windows 在发送新尺寸首帧前释放远程输入，发送 `display/resize` 后沿用 `display/frame/<时间戳>` 和 `display/seen/<时间戳>` 完成呈现确认，再建立新的输入序列。旧版接收端沿用固定分辨率。

Android 解码能力符合要求时，offer 用 `a=x-romate-uhd:1` 和 `max-recv-level=e033` 请求 4K。120 FPS 屏幕另用 `a=x-romate-high-refresh:1` 声明。Windows `RMA6` 和 `RMA7` 管道能力位 `8` 代表最高 3840×2160，帧率档限制为 15、24、30 FPS，三个码率档分别为 4、9、18 Mbps。它与 1080p 高刷能力互斥。没有对应屏幕或硬件能力时，仍沿用原来的 720p 或 1080p 协商。 [RFC 6184](https://www.rfc-editor.org/rfc/rfc6184.html#section-8.2.2)

支持 2560×1440、60 FPS 解码的接收端额外声明 `a=x-romate-qhd:1` 与至少 Level 5.1。支持 3840×2160、60 FPS 时声明 `a=x-romate-uhd60:1`，同时保留 4K 尺寸声明并用 `max-recv-level=e034` 表示 Level 5.2。Windows 编码管道位 `32` 表示 1440p60，位 `64` 与 4K 位 `8` 同时出现才表示 4K60。两种模式均支持独立帧率档 `4`，但不能同时设置 1080p 高刷能力位。60 FPS 的码率可独立调节，附加高码率档分别为 18 和 32 Mbps。旧版 4K 接收端继续使用 30 FPS。较早版本主机收到仅宣告 Level 5.2 的新版接收端时可退到基础画质，两端升级后可使用新档位。 [RFC 6184](https://www.rfc-editor.org/rfc/rfc6184.html#section-8.2.2)

自动模式从清晰档起步。每秒采样一次，Android 以 `quality/net/<丢包千分比>/<RTT毫秒>/<抖动缓冲毫秒>/<NACK每秒>` 报告接收数据。RTT、抖动缓冲和 NACK 无可用数据时填 `-1`。主机最多每 900 ms 处理一次有效反馈，遥测间隔超过 3 秒时重新计数。手动模式优先。

支持 60 FPS 时追加 `/<解码丢帧千分比>`，缺少数据时填 `-1`。连续两次达到任一条件时降一档。丢包达 3.5%、每秒至少 6 次 NACK、抖动缓冲达 180 ms、解码丢帧达 4%，或 RTT 达 350 ms 且抖动缓冲达 75 ms。连续八次丢包不高于 0.8%、RTT 低于 200 ms、抖动缓冲不高于 100 ms 时升一档。具备 NACK 或解码丢帧统计时，还要求每秒最多一次 NACK、解码丢帧不高于 1%。支持 60 FPS 时，自动模式可以升到该档。 [WebRTC 统计](https://www.w3.org/TR/webrtc-stats/)

## 会话内显示器切换

DXGI 暂时无法采集时，采集程序以退出码 `42` 报告。主机暂停输入，复用显示器切换的 `display/wait` 和首帧确认，增加 `display/recover` 让新版 Android 显示恢复提示。主机在同一会话内重试原输出。若该屏幕的可见桌面坐标变化或恢复超时，会话结束并等待新的授权连接。

支持视频呈现回调的 Android 在 `romate-session/1` 发送 `display/1`。主机在采集成功后发回 `display/list/<当前ID>/<ID>,<宽>,<高>,<主屏>[/…]`，最多 16 项。ID 是 `DISPLAY` 加 1–4 位数字，宽高是桌面物理像素，主屏字段为 `true` 或 `false`。不协商此功能的接收端可继续观看初始显示器。

Android 用 `display/set/<ID>` 选择列表中的另一块显示器。主机接受切换后发送 `display/wait`，暂停已获准的键鼠输入并释放保持状态。新编码器继续使用同一 RTP 轨道、序号和时钟，主机发出 `display/frame/<八位十六进制RTP时间戳>` 标记新显示器的首帧。Android 从 WebView 的视频呈现回调取得已呈现帧的 RTP 时间戳。确认呈现到达该边界后发送 `display/seen/<时间戳>`。主机更新当前显示器，并复用输入通道的 `sync` 握手后恢复键鼠。观看权限保持原审批范围，未收到呈现确认时不会恢复输入。

## 系统音频控制

Android 在初始 SDP 的会话级属性中发送 `a=x-romate-audio-control:1`。Windows 单独批准系统音频、协商出 Opus 接收音轨并建立可靠有序的 `romate-session/1` 后，向 Android 发送 `audio/1`。这时 Windows 已具备启动采集的条件，默认停发。未批准声音的主机不发布该能力。

- `audio/on/<序号>` 请求启动发送，`audio/off/<序号>` 请求停发。序号从 1 开始按规范十进制无符号 32 位整数递增，主机忽略旧请求。
- `audio/stopped/<序号>` 仅在相应静音请求的采集进程已退出后发送。`audio/failed/<序号>` 表示启动或发送失败，音频可以独立重试。
- 检测到连接中断会暂停采集。收到原会话的新探测后，仅在最新请求仍开启时恢复。静音间隔计入 RTP 时间戳，序号按实际发送的 Opus 包递增。只支持原音频协议的一端接入时，继续使用逐次审批和原来的接收端静音。 [RTP 时间戳与序号](https://www.rfc-editor.org/rfc/rfc3550.html#section-5.1)

## 键鼠权限与消息

- `allow <核对码>` 始终授予仅观看。主机只有在以 `-enable-control` 启动时才接受单独的 `control <核对码>` 确认。
- `romate-input/1` 使用可靠有序 DataChannel。主机显示控制状态、接通会话并写出首个媒体样本后发送文本 `enabled`。控制数据使用二进制，整数为小端。
- `romate-motion/1` 无序且零重传。固定 12 字节，依次为 `epoch:u32`、`seq:u32`、`x:u16`、`y:u16`。仅应用当前轮次且序号更新的移动，丢弃跨轮次或过期移动。客户端按动画帧合并高频移动。

| 可靠消息 | 首字节 | 后续字段 |
| --- | --- | --- |
| 键状态 | 1 | 受支持的 Windows VK 字节、状态 0/1 |
| 鼠标按钮 | 2 | `epoch:u32, x:u16, y:u16, button:u8, down:u8`。按钮 0/1/2 对应左/中/右 |
| 滚轮 | 3 | `epoch:u32, x:u16, y:u16, steps:i8`，每条为 ±1 至 ±8 格 |
| 输入文字 | 4 | 1–256 字节的 UTF-8 文本，排除控制字符 |
| 释放保持状态 | 5 | `epoch:u32` |

按钮、滚轮和释放消息的 `epoch` 从 1 开始递增。按钮和滚轮在可靠路径上自带坐标，独立于无序移动到达顺序。坐标以去掉画面黑边后的当前显示器为基准，范围为 0–65535。未授权的会话关闭输入通道。控制结束时停止注入，尝试释放该会话尚持有的按键与鼠标按键。

主机在已授权且能查询焦点时，经输入通道通告 `focus/1`。Android 在两次相近的触屏左键点击后按可靠顺序发送 `focus/<八位十六进制请求号>`。主机用限时子进程查询 Windows UI Automation 可编辑状态，只在焦点可编辑且输入轮次仍一致时回显请求号。Android 此时可打开系统键盘。虚拟按键沿用原输入消息，鼠标映射在 Android 本地处理。

## 文本剪贴板

Android 建立可靠有序通道 `romate-clipboard/1`。Windows 图形端只在本次会话单独批准剪贴板后保留该通道。共享开始后，主机发送 `ready/<epoch>`，其中 `epoch` 为 16 个小写十六进制 ASCII 字符。双方发送的二进制帧由该前缀和 1–1000 字节 UTF-8 文本组成。端点拒绝无效 UTF-8、NUL 和过期轮次，每方向最多每 250 毫秒接受一条。

连接中断时，主机使当前轮次失效并尝试发送 `paused/<epoch>`。双方清空接收预览。原会话恢复后使用新的轮次，丢弃旧轮次的网络包和本地发送指令。Windows 文本经图形版私有管道传给主机，Android 文本经本地 WebView 桥传给控制界面。

剪贴板授权生效后，两端用 `sync/<epoch>/<0|1>` 通知各自的自动同步选择。双方默认开启，收到同一轮次的双端允许后才同步此后新复制的文本。任一端关闭时停用自动同步，手动模式仍可用。写入带本地隐私标记以防回发。Android 只在活动会话界面读取和写入，网络恢复后以新轮次重新交换选择。

## 文件传输

已单独批准的 Windows 图形会话保留 Android 创建的可靠有序 `romate-file/1` 通道。主机发送 JSON `ready` 帧和 16 位小写十六进制轮次。双方可发送带轮次、传输 ID、文件名和大小的 `offer`。文件大小为 0–128 MiB，文件名是最多 128 字节的单个 UTF-8 文件名。每次只交换一个文件，接收方明确发送 `accept` 才开始发送正文。

二进制帧以 16 字节 ASCII 传输 ID 开头，后跟最多 1000 字节文件正文。发送端每 10 毫秒最多发送四帧，并限制发送队列。每 16,000 字节要等接收端写入并返回累计偏移量 `ack` 后再继续。尾块可以更短。`finish` 提供 SHA-256，接收端核对长度和哈希后返回 `done`。`cancel`、超时、断开或检测到网络中断均结束当前传输并清理临时内容。恢复后使用新轮次重新发起。

Android 打开系统文件选择器前经会话通道发送 `file-picker`。在获准传输的会话中，Windows 最多容许 90 秒的 WebView 后台心跳间隔。ICE 断开仍按原机制处理。选择器返回时发送 `file-picker-end` 恢复常规心跳时限。

## 原会话恢复

- 新端点通过 `romate-session/1` 互发 `recover/1`。独立的 `romate-health/1` 使用无序和零重传模式，主机发送短期 `probe/<序号>` 挑战，Android 回显。两秒内未确认时同时在可靠会话通道发送同一挑战。丢失心跳或 ICE 暂时断开时，主机保留原 WebRTC 会话最多 20 秒。Android 显示网络中断状态，并在收到新探测且实际解码新视频帧后恢复实时统计。
- 主机进入等待恢复时停止键鼠注入，释放该会话尚持有的输入。确认原连接恢复后，主机在 `romate-input/1` 发送 `sync/<八位十六进制epoch>`。Android 清空本地输入状态并在同一有序通道回显。主机在接收回显前丢弃所有输入，完成同步后才发送 `enabled`。无序移动使用新 epoch。仅观看会话保持原审批权限。
- 跨网 Android 端通过已批准的可靠通道发送 `restart/1`。Windows 建立短期信令租约后，在同一通道发送 `restart-key/<32字节种子的无填充Base64url>`。网络地址变更或持续丢失心跳时，Android 在原 PeerConnection 发起 ICE Restart。双方保留原 DTLS 指纹、媒体方向与通道，并为本轮生成新 ICE 凭证。Windows 在应用提议前主动暂停输入并清除旧心跳；应答发布后等待新探测与原有输入同步。
- `stop` 和关闭控制窗口可随时结束会话。只支持原路径恢复的端点继续使用心跳机制。 [信令 API](API.md) · [RFC 8445](https://www.rfc-editor.org/rfc/rfc8445.html)

## 会话光标位置

通过授权会话的 `romate-cursor/1` 无序且无重传的数据通道，Windows 在正在共享的活动显示器内发送物理光标位置。固定七字节数据由小端 `uint16` 序号、可见标记和两个小端 `uint16` 归一化坐标组成。状态以最多每秒 30 次采样，静止时每秒刷新一次。离开共享显示器、切换画面、失联或离开普通输入桌面时隐藏位置。Android 用实际渲染区域映射坐标并忽略乱序记录，触屏、键鼠及仅观看共用该显示。该通道无需控制授权，也不接收输入命令。 [物理光标坐标](https://learn.microsoft.com/en-us/windows/win32/api/winuser/nf-winuser-getphysicalcursorpos)
