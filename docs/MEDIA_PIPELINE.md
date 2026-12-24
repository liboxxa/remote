# 媒体链路

## 0.1.53 自动码率与画面稳定性

Windows 按[同帧大包到达间隔](NETWORK_DESIGN.md#0153-直连时延与发送节奏)估计可用吞吐量。独立自动码率在原档位目标内取约 80% 作为编码预算，给音频、控制和重传留出余量。下降至少 30% 时立即收紧，常规调整至少相隔两秒，忽略小幅波动。手选码率、没有有效估值时取消预算。驱动不支持在线改码率时，仍依赖原有档位调节和恢复机制。关键帧或复杂画面的瞬时码率可以超过目标。

全自动模式在当前和上一个 20 秒窗口记录同尺寸最大帧，以像素面积推算升级后的关键帧传输时间。半尺寸升至约 2/3 时预算为 440 ms，从 2/3 升至最高时为 340 ms。升档后四秒内实测大帧预计超过 500 ms，且有明显缓冲并伴随排队或丢包重传时退回一档。已经稳定的画面，若相隔至少两秒的新反馈仍表明传一帧需要超过 650 ms，也退一档。两种情况均在当前路径等待十秒再尝试升档。持续可用带宽恢复后仍能回到原尺寸。

当视频流量低于估计容量一半、无丢包、无重传请求且持续解码时，单独的播放缓冲偏高不再触发全自动降档。自动静止降帧时减少重复发送相同的大关键帧，丢失画面、主动请求、切屏仍走原恢复流程。详见[本机管道及反馈条件](PROTOCOL.md#会话内画质)及[实测](PERFORMANCE.md#0153-弱网直连实测)。

## 0.1.51 的自动调节与 Android 最高档

独立画质反馈保留每条路径近期的往返时延和抖动缓冲低值。连续两个窗口 RTT 比低值高至少 75 ms，且解码前平均缓冲达到 80 ms 并比低值高至少 45 ms 时，先减自动码率，保留帧率与尺寸。单次反馈同时满足丢包至少 10%、每秒 NACK 至少 20 次、缓冲至少 200 ms 时可立即减一档。路径重置或反馈中断超过 3 秒会丢弃旧基线。固定高 RTT 本身不会触发排队判定。

播放开始后，若窗口内有至少 32 个包、无新解码帧且达到上述丢包和 NACK 阈值，接收端用 `-1` 标记缺失的缓冲和掉帧数据，仍报告拥塞。连续 2.5 秒满足条件就复用原卡顿救援请求及冷却时间。手选档位保留，暂停与切屏不触发这条新路径。参考 [WebRTC 累计缓冲时间](https://www.w3.org/TR/webrtc-stats/#dom-rtcinboundrtpstreamstats-jitterbufferdelay) 与 [实时媒体拥塞控制目标](https://www.rfc-editor.org/rfc/rfc8836)。

Android「画质」内的「全部最高」按本轮协商选择最高可用码率、帧率及最高分辨率，「全部自动」一起恢复。高刷检查包含当前模式可无缝切换的替代刷新率。1440p120、1600p120 和 4K60/120 要求硬解、尺寸和速率、码率及 AVC 档级均满足。优先使用厂商性能点，缺少表格时要求同尺寸实测帧率范围下限至少达到目标减 1 FPS。有明确较低性能点或缺乏证据时不开放相应高档。参考 [Android 能力与性能估计](https://developer.android.com/reference/android/media/MediaCodecInfo.VideoCapabilities) 与 [刷新率选择](https://developer.android.com/media/optimize/performance/frame-rate)。

支持 AVC Level 5.2 的 Android 控制端可以单独声明 2560×1440 或 2560×1600 的 120 FPS 能力，最高目标码率 48 Mbps。主机按原屏比例缩放，先试双方可用的 4K120，再试 2K120。NVENC 使用 P2，Media Foundation 仍需试编并检查关键帧。保留原有 60 FPS 及低档。实际发送和解码速度以会话测量为准。[协议](PROTOCOL.md#会话内画质)

## 采集与编码

Windows 用 Win32 枚举最多 16 个活动显示器，按显示器句柄、名称和物理区域匹配 DXGI 输出。正常路径通过 Desktop Duplication 获取 D3D11 纹理。驱动当前屏幕的 NVIDIA 适配器优先使用 NVENC。其他适配器或 NVENC 不可用时，Windows 在 Media Foundation 注册的硬件 H.264 编码器上逐档试编，直至 720p30，再试系统软件编码。Android WebView 和 Windows WebView2 使用本机解码组件。

没有可用的硬件适配器、D3D11 或桌面复制接口，或桌面复制实例已满时，使用 GDI 读取已选显示器，最高限制在 1920×1080。每次复制前后都要求交互窗口站 `WinSta0`、当前接收输入的 `Default` 桌面以及原显示器名称和物理区域。拒绝访问或丢失桌面时暂停采集。锁屏、安全桌面、无活动显示器和缺少系统媒体组件仍会限制使用。

纯 CPU 路径轮换两张自顶向下的 DIB，比较原始像素后只对变化帧做面积缩放及 BGRA 到 NV12 转换。原始两张位图合计最多 64 MiB，超限、缩放比例过大或分配失败时退回目标尺寸的 HALFTONE 缩放。光标直接合成在视频里。部分基本显示驱动仍可能有较低的刷新率或不支持受保护内容。

采集进程返回 42 时重新核对原屏，返回 43 时停用本会话的 NVENC，返回 44 时停用 Media Foundation 硬编。DXGI 持续五秒没有第一幅画面时返回 45，改用 GDI。命令管道先关闭时最多保留 500 ms 读取退出原因。首帧总等待上限 8 秒，输出后连续 5 秒无完整帧会重开采集，发送阻塞期间暂停此计时。首次初始化卡住或一分钟内再次卡住时改走 GDI 和软件编码。切换期间挂起输入，原屏丢失时仅在原有 20 秒期限内等待，几何变化后要求重新连接。下一次连接仍会重新探测硬件。

Windows 先在双方可用的高清档中按偏好试编硬件编码器，三秒后不再发起新的硬件探测。一个软件 4K120 关键帧成功不能证明它比硬件 4K60 更流畅。驱动拒绝动态码率时，先验证新实例的关键帧和参数集再切换。如果驱动只允许一个实例，同尺寸下仍能调整发送节拍，同时回报保留下来的码率。

控制端按档位最高码率判断解码能力。Android 还会核对 4K60 和 4K120 对应的性能点。Windows 的多项探测共用 1.5 秒期限，单个查询超时保留其他已完成的结果。双端协商 1080p60 和 120 后，自动帧率可以从 60 升到 120。刷新偏好、源屏幕和两端能力共同决定上限。

独立帧率模式的全部档位都统计发送端负载，包括固定尺寸的 RMA6。在反馈间隔内统计至少 500 ms 视频，忽略单次达到 200 ms 的长间隔。至少三次延迟且额外耗时超过总时长四分之一时积累压力。自动分辨率积满五次降一档，之后等待 20 个有效窗口再尝试升分辨率。固定尺寸、手动分辨率或最低分辨率时改为降低自动帧率。接收端解码耗时接近采样时长时暂停提高像素吞吐量，有持续掉帧时优先降帧。完整帧到达但解码严重滞后时按[画质协议](PROTOCOL.md#会话内画质)救援。

锁屏、显示模式变化、设备丢失、旋转及 DPI 均进入真实设备测试。 [DXGI](https://learn.microsoft.com/en-us/windows/win32/direct3ddxgi/desktop-dup-api) · [MediaCodec](https://developer.android.com/reference/android/media/MediaCodec)


Windows 探针已验证 DXGI 桌面纹理通过 D3D11 GPU 内复制进入 NVENC H.264。动态分辨率路径复用三个已注册的输入纹理与一个位流缓冲，用同步方式取回码流。后续产品路径按硬件性能和延迟测量选择颜色转换、缓冲深度和编码策略。 [实测](PERFORMANCE.md)

## 局域网实时路径

0.1.36 双端协商视频内光标后，采集程序也处理仅有指针变化的 DXGI 帧。D3D11 在干净的桌面纹理上合成系统报告为独立可见的指针，支持彩色、单色 AND/XOR 及遮罩彩色形状。旋转、缩放和编码复用现有管线。驱动已将指针画入桌面时，直接传输桌面像素。 [DXGI 桌面指针](https://learn.microsoft.com/en-us/windows/win32/direct3ddxgi/desktop-dup-api#updating-the-desktop-pointer)

0.1.46 支持动态分辨率的会话从半宽半高、流畅码率和 15 FPS 起播。控制端出现连续健康的解码反馈后逐档恢复，手动画质选择可以立即生效。

0.1.45 的 4K120 档使用 H.264 Constrained Baseline Level 6.0，超清档目标 80 Mbps。Windows 控制端查询 WebView2 的解码能力，Android 同时检查显示刷新率、用户偏好和 MediaCodec 能力。被控端按显示器原生尺寸和刷新率协商，不放大低分辨率源。NVENC 在此模式使用低延迟 P2。其他适配器通过 Media Foundation 枚举 H.264 硬件编码器，支持 D3D11 的驱动可在 GPU 上完成 BGRA 到 NV12 转换。媒体类型、首个 IDR 和参数集通过探测后才启用相应档位；硬件编码不可用时使用系统软件编码。120 FPS 代表目标，实际达到的帧率在控制端查看。 [性能基线](PERFORMANCE.md)

Windows 使用 DXGI 获得选中显示器的纹理。D3D11 在 GPU 上按原始比例缩放。普通会话上限为 1280×720，NVENC 使用 H.264 Constrained Baseline Level 3.1。全高清会话上限为 1920×1080，60 FPS 用 Level 4.2，支持 120 FPS 的会话用 Level 5.1。Windows 的 Pion 进程通过本地管道逐帧读取 Annex B，封装为加密 WebRTC 视频。Android WebView 报告实际尺寸、解码帧数和近一秒的解码帧率。

软件编码仍用 D3D11 缩放，回读缩放后尺寸的纹理并转换为 NV12，再使用 Media Foundation 的同步 H.264 MFT。0.1.44 在控制端协商 Full HD、被控屏幕刷新率至少 59 Hz 时先用系统编码器试编一帧并校验码流，再启用 Constrained Baseline Level 4.2，最高 1920×1080、60 FPS。按原比例缩放，清晰档目标 11 Mbps、高清档 16 Mbps。协商或试编条件不满足时沿用 Level 3.1、最高 720p30。x64 SSE2 进行与标量公式一致的 NV12 转换，画面未变时复用该帧的只读像素。支持 RMA7 的接收端可以在 50%、约 67% 和最高分辨率间切换。软件路径先按新尺寸建立系统编码器，成功后替换原实例，保持同一 WebRTC 视频轨。仅修改码率或帧率时优先沿用当前编码器。DXGI 暂时不可用仍按原捕获恢复路径处理。 [Microsoft H.264 编码器文档](https://learn.microsoft.com/en-us/windows/win32/medfound/h-264-video-encoder)

Android 的画质菜单提供自动、流畅、均衡和清晰。三个手动档的编码目标分别为 1.0 Mbps / 15 FPS、2.2 Mbps / 24 FPS 和 4.0 Mbps / 30 FPS。切换时 NVENC 在同一编码会话重设目标，并生成 IDR。主机根据实际生效档更新 RTP 时间戳节拍并回报给 Android。 [NVENC 编程指南](https://docs.nvidia.com/video-technologies/video-codec-sdk/13.0/nvenc-video-encoder-api-prog-guide/) · [画质协议](PROTOCOL.md#会话内画质)

新版两端提供独立的「画质」与「帧率」。画质控制码率，帧率控制编码节拍。手动选择一项时，另一项仍可自动调整。手动帧率支持 15、24、30 FPS，符合条件时可选择 60 或 120 FPS。Android 会话左上角显示解码分辨率、生效的编码档位、实测解码帧率和当前 WebRTC 路径。 [独立设置协议](PROTOCOL.md#会话内画质)

编码器支持动态调整时，侧栏提供独立的「分辨率」。手动档选择协商尺寸的 50%、约 67% 或最高档。独立自动调节时，网络拥塞连续两个窗口可降低码率，解码负载优先降帧率。分辨率需要积累五个压力窗口才会降低，网络改善后累计十个恢复窗口升一档，低延迟且稳定解码的采样可计作两个窗口。介于两种条件间的采样会抵消一个已积累窗口。Windows 用同一个 NVENC 会话重设尺寸，立即发送带 SPS 和 PPS 的 IDR。远程输入在新画面呈现后重新同步。 [NVENC 重配置](https://docs.nvidia.com/video-technologies/video-codec-sdk/13.0/nvenc-video-encoder-api-prog-guide/index.html#reconfigure-api) · [分辨率协议](PROTOCOL.md#会话内画质)

在具备原生 4K 尺寸的横向 Windows 显示器、GPU 和接收端均支持时，可输出最高 3840×2160、60 FPS，使用 H.264 Level 5.2。60 FPS 资格不足时，已支持 4K 的设备继续使用 4K30。分辨率低于原生 4K 时，具备条件的 1080p120 会话优先保留高刷新模式。Android 首页「连接时优先分辨率（最高 60 FPS）」开启后，下次连接不申请 120 FPS。2K 档按源比例选择能比 1080p 多保留像素的尺寸。通常上限为 2560×1440，0.1.37 双端确认 1600p60 能力后上限为 2560×1600，沿用 Level 5.1 及同档码率。2560×1600 源屏在这两种条件下分别发送 2304×1440 或原生 2560×1600。 [独立设置协议](PROTOCOL.md#会话内画质) · [Android 编解码能力](https://developer.android.com/reference/android/media/MediaCodecInfo.VideoCapabilities)

自动画质在桌面静止时复用最近一次纹理，以约 4 FPS 编码和发送。光标合成进视频时，进入静止档前等待 1 秒，避免移动鼠标时的短暂停顿反复触发降帧。其余路径等待 200 毫秒。采集和读取编码命令仍按当前档位检查，桌面变化、新分辨率或关键帧请求可以提前触发编码。主机将跳过的时间计入视频 RTP 时钟，避免静止期间与 Opus 时钟的累计偏移。手动档维持选定帧率。 [DXGI 帧信息](https://learn.microsoft.com/en-us/windows/win32/api/dxgi1_2/ns-dxgi1_2-dxgi_outdupl_frame_info) · [RTP 时间戳](https://www.rfc-editor.org/rfc/rfc3550.html#section-5.1)

Android 和 Windows 控制端只在链路健康且键鼠控制生效时请求最低播放缓冲。0.1.43 在统计不足、持续重传并积累播放缓冲、链路恢复或退出控制时恢复接收端自适应缓冲。实际缓冲和解码耗时由接收设备与网络决定。 [WebRTC 接收端缓冲目标](https://developer.mozilla.org/en-US/docs/Web/API/RTCRtpReceiver/jitterBufferTarget)

在可用的直连 UDP 控制会话上为视频帧附加播放延迟提示。低时延路径要求 RTT ≤ 80 ms、抖动 ≤ 20 ms、丢包率 ≤ 0.5%。未播放远端声音时请求立即呈现，播放声音时允许接收端在 0–100 ms 内安排视频。0.1.53 同时支持[较高 RTT 的干净直连](NETWORK_DESIGN.md#0153-直连时延与发送节奏)。仅观看、链路恢复、统计不足或不满足条件时使用自适应播放。扩展位于 RTP 包头，Windows 原生光标仍由桌面视频承载。 [WebRTC 播放延迟扩展](https://webrtc.googlesource.com/src/+/main/docs/native-code/rtp-hdrext/playout-delay/README.md)

设备支持 60 FPS 时，画质菜单提供 60 FPS 档，目标码率 8 Mbps。自动模式可按网络和解码反馈升到 60 FPS，或降回 30、24、15 FPS。Windows 当前显示刷新率接近或超过 120 Hz，且 NVENC 和 Android 硬件解码、屏幕模式符合条件时，画质菜单加入 120 FPS 档，目标码率为 14 Mbps。Android 在编码器确认换档后向系统请求可用的高刷新率。切换显示器后，如新屏幕无法提供当前档位，自动恢复可用画质。 [Android 编解码能力](https://developer.android.com/reference/android/media/MediaCodecInfo.VideoCapabilities) · [Android 屏幕帧率](https://developer.android.com/media/optimize/performance/frame-rate)

独立设置中的清晰档在 1080p、1440p 和 4K NVENC 路径的目标码率分别为 11、22、36 Mbps，可用的高清档分别为 16、32、50 Mbps，符合高刷新协商的 1080p 超清档为 26 Mbps。支持时间自适应量化的 NVENC 硬件将更多码率用于可在连续帧利用的细节。流畅和均衡档维持原预算，自动模式可根据弱网反馈降档。最高分辨率保持源画面比例，受显示器、编码器和控制端解码能力共同约束。 [文字画质实测](PERFORMANCE.md#2026-12-11--高清和超清文字)

接收端失去解码所需的画面时可通过 RTCP PLI 请求新关键帧。主机为当前视频轨合并请求，最多每秒触发一次 NVENC IDR，并随帧附带 SPS 和 PPS。 [RTCP PLI](https://www.rfc-editor.org/rfc/rfc4585.html#section-6.3.1)

在无鼠标设备、Win32 隐藏或抑制指针且 DXGI 没有提供可见指针图像时，0.1.44 按 Windows 物理坐标合成当前系统指针。系统未返回形状句柄时使用 Windows 系统箭头。仅指针移动也会更新画面，坐标限制在所共享的显示器内。DXGI 报告独立指针可见但缺少形状时同样可取系统形状。 [DXGI 指针语义](https://learn.microsoft.com/en-us/windows/win32/direct3ddxgi/desktop-dup-api#updating-the-desktop-pointer)

## 显示器切换

Windows 列出可用硬件适配器驱动的活动 DXGI 输出，优先共享可用主屏。Android 在拥有多块可用显示器的会话顶部显示「显示器」。切换时 Windows 回收原编码进程并启动选中显示器的采集，在同一 WebRTC 视频轨发送新 IDR。D3D11 在 GPU 上处理缩放及 DXGI 纹理旋转。Android 确认呈现新画面后才恢复已获准的键鼠控制。Windows 将指针坐标映射至选中显示器在虚拟桌面中的物理区域，包括负坐标。检测到目标显示器的名称或位置变化时停止注入。 [DXGI 纹理旋转](https://learn.microsoft.com/en-us/windows/win32/direct3ddxgi/desktop-dup-api) · [切换协议](PROTOCOL.md#会话内显示器切换)

## Windows 系统音频

Windows 为每次会话单独批准系统音频。两端支持按需控制时，Android 开启声音后，独立采集进程通过 WASAPI Loopback 读取默认播放端点，转换为 48 kHz 双声道。PCM 队列最多缓存三个 20 毫秒帧，libopus 以 96 kbps 为目标码率输出 20 毫秒包。Pion 将 Opus 和 H.264 通过同一个 WebRTC 会话发送。采集进程停止时仍可继续观看视频。 [WASAPI 环回采集](https://learn.microsoft.com/en-us/windows/win32/coreaudio/loopback-recording) · [Opus RTP 封装](https://www.rfc-editor.org/rfc/rfc7587.html)

双端协商声音转播后，获准远程控制的接收端默认开启播放。Windows 用独立进程静音当前默认输出，采集器按同一设备 ID 读取环回音频。守护进程借助主机持有的管道判断会话是否存活，关闭声音、会话结束或主机进程退出后，释放自己设置的静音。原先已静音的设备继续静音，音量百分比保持原值。检测到默认输出切换时，先释放旧设备再选择新设备。

Android 首页「设置」中的「远程控制时在本机播放声音」控制下次连接的默认行为。Windows 控制端的对应设置是「控制其他电脑时在本机播放声音」。仅观看时，接收端在收到声音授权后显示「开启声音」。静音会立即关闭 Android 播放，同时请求 Windows 停止采集和发送。Windows 发回采集结束回执，断开会话时也会回收采集进程。 [声音控制协议](PROTOCOL.md#系统音频控制) · [音频验收步骤](TEST_PLAN.md#windows-系统声音)
