# 测试计划

## 连续滚动的文字

在同一台 NVIDIA Windows 电脑上，分别用 `./scripts/Build-FeedbackProbe.ps1 -EncoderOnly -Scene Native -ScrollText -Source <源码目录>` 处理两份源码。仅把返回的 `Encoder` 用于对照。这个工装使用独立的 `RMS7` 管道头，不作为主机运行文件分发。

用 `python scripts/Test-NvencTextQuality.py <旧工装> <候选工装> --ffmpeg <ffmpeg> --scroll --fps 60 --frames 360` 取样。再比较 30 FPS 的 180 帧和 `--rate 3` 下 120、144 FPS 各 600 帧，交换顺序复测。记录管道所报尺寸和档位、首帧、峰值、总字节、取样区域的 PSNR、平均输出帧率和最长读取间隔。用两版未插桩的编码器和 `--motion`、`--motion --viewport 1080` 分别复核突变与缩放。检查普通预设、驱动回退、高刷、自动静止和 HEVC、AV1 的独立用例。

## 同一画面的帧尾纠错

1. 在根目录执行 `go test -race -count=10 -run '^TestRepair' ./apps/windows-host/lan`。逐字节对照 Pion 的 FlexFEC-03 编码，覆盖 8–15 包的短掩码、第 16 个位置的扩展掩码、短 NAL、结束标记、序号与时间戳回绕、路径切换、超时和源缓冲复用。应保持媒体先发、修复包长度上限和原有分组预算。用 `go test -run '^$' -bench '^BenchmarkPictureRepair$' -benchmem -count=6 -cpu=1 ./apps/windows-host/lan` 单测每 8 个分片的时间和分配量。
2. 在专用 Android 模拟器上用隔离时间戳 APK、1080p 合成图案、模拟输入和 `Test-LanEmulator.py --weak-link tail --feedback --stamp-start --weak-trace`，对照加 `--without-repair`。在 5 个时段各扣住一个带结束标记的短包及其重传。检查双方的协商、5 个目标 RTP 时间戳、发送修复包数量和大小、实际视频回调、NACK、每次按松和断开。改用 `parity` 复测非末包。用 `tail16` 只对最后 16 个分片启用分组，选中实际使用第二段掩码的短末包。仅这三种夹具强制按分组选包和修复。
3. Windows 端使用 `Test-WindowsController.py --synthetic --playout-network tail --frame-trace <新文件> --feedback-encoder <隔离编码器>`，另指定测试主机目录和本机信令程序。使用 `Build-FeedbackProbe.ps1 -EncoderOnly -Scene Native` 生成带图案标记的编码器。复测 `--without-repair`、`parity` 和 `tail16`。从第 31 秒起，每 5 秒选一个分片，核对保存的 `repair` 结果、按松、每次画面反馈和回调间隔。两平台共用 14 Mbps、附加 75 ms 的合成出口，操作与选档节拍不同。
4. 另测 `loss8` 与 `bucket`，保留产品的纠错判定和开销控制。分开报告解码端负载、实际修复流量、操作匹配和回调。WebView 的原始 `fecPacketsDiscarded` 值可能以字节计，不能直接解释为丢弃的包数。收到纠错数据也不能替代呈现证据。

## Android 离线启动与首次连接

1. 在项目根目录用 JDK 17 或更新版本执行 `python scripts/Test-AndroidLogic.py`。用可控时钟检查在线立即开始、离线等待、更换网络、短时掉线、旧页面的重复完成事件、超时和会话过期。再用 `node scripts/Test-ReceiverRecovery.js` 核对浏览器端候选收集、重试和取消。
2. 专用、可丢弃的 Android 模拟器中，用 `Test-LanEmulator.py` 的合成主机与会话。仅在该虚拟设备上关闭网络后冷启动，在等待中恢复虚拟 Wi-Fi，另测恢复虚拟数据网络、先恢复再点连接、已打开页面后断网。每次先验证错误证书拒绝，正确邀请只提交一次，核对双方确认码，批准后等待解码并断开。添加阶段计时只能用隔离构建，不在日志记录邀请、候选、地址或确认码。
3. 在等待阶段分别取消、切回系统主页或保持断网直到超时。恢复网络后均须没有提交或授权请求，用户重新连接后才可继续。另在隔离 APK 中模拟默认网络查询返回空、虚拟 Wi-Fi 仍有 IPv4，验证局域网邀请可按原流程连接。这个测试只模拟系统查询结果，需另用无网关局域网和实体蜂窝网络验证实际可达性。

## 静止画面选档延迟

1. 用 `go test -race -count=10 -run 'TestIdle(Profile|Wake|Refresh)'` 在 `apps/windows-host/lan` 内验证首帧后自动节拍、连续合并、普通帧取消、写入阻塞、固定帧率、停止采集和请求刷新冷却期。测试只用虚拟时钟和内存管道。
2. 设 `REMOTE_TEST_NVENC` 为刚构建的编码器完整路径，在根目录运行 `go test -count=2 -v -run '^TestIdleNativeProfileRoundTrip$' ./apps/windows-host/lan`。生成静止图案，五次选档到生效状态的中位数应小于 170 ms。再等一帧静止画面，10 ms 后请求刷新，应在 200 ms 内收到 IDR。只选此合成用例。
3. 运行 `python scripts/Test-NvencStream.py --encoder <编码器> --idle --idle-profile --stable-gop` 和 `python scripts/Test-NvencStream.py --encoder <编码器> --idle-profile --software`。核对唤醒与设档分离、码率生效、没有额外强制 IDR、自动节拍复原，以及稳定与恢复状态下的周期关键帧。

## 位置回报与输入释放

运行 `go test -race -count=10 -run 'Test(Cursor|LegacyCursor)' ./apps/windows-host/lan`。使用虚拟时钟和模拟设备，验证快速移动时仅发最新版本、静止操作仅多采样一次、缓冲积压后不补发过期确认、暂停清空通知、取消后停止发送及旧端七字节格式和频率。另用下节的隔离 APK 分别测 `lan`、`ackgap` 与 `loss8`，分开记录光标回报和画面响应、匹配分母及按松次数。

用 `--weak-link cursorloss --feedback --weak-trace --stamp-start`，在首个编码帧后第 14 至 62 秒的每个 4 秒窗口丢掉首个新轮次的位置回报。实验保留主机记账、后续刷新和所有实际操作。须检查恰好 12 个丢失点，每个窗口仅一次，按松全部送达，比较收到位置回报的点击占比和延迟。该丢失由隔离主机在提交数据通道前模拟，单独计数，不计入 UDP 丢包。

Windows 在 `scripts/Test-WindowsController.py --synthetic --playout-network hover` 下使用合成视频和惰性主机。8 Mbps 出口附加 39 毫秒延迟。WebView2 每 410 毫秒发一次鼠标悬停，依次保留全部消息、略过首个移动、略过首份反馈、两者都略过，循环六次。由隔离主机在输入处理前和光标发出前按移动序号选择消息。核对 24 次位置只应用一次且在 400 毫秒内确认，全程无按键、点击或暂停。计时从 DOM 事件派发到同序号光标回报。用 `node scripts/Test-DesktopInput.js` 复验连续移动、旧主机、撤权、失焦和积压时的行为。

用同一套合成主机执行 `scripts/Test-WindowsController.py --synthetic --playout-network motion`。WebView2 依次按 60、120、144 和 240 Hz 请求鼠标移动，每段 4 秒。计数以浏览器实际派发的事件为准。核对有序递增的移动序号、每段最后一次移动的应用和确认、没有额外按键或暂停。报告从派发到写入通道、惰性主机处理与首次返回相同序号的延迟，以及连续位置回报的间隔。前后两端使用同一 Windows 计算机。主机时间由系统时钟与页面时间原点换算，存在毫秒级偏差。该用例不测屏幕呈现。

默认由合成主机施加 39 毫秒出口延迟。只有 `motion` 场景可以另指定 `--motion-delay <0–150>`，分别以 7、39、90 和 150 毫秒复测。每段第 500 毫秒起，以 1 毫秒为间隔计算当前时刻与最新已确认位置的原始输入时刻之差。仅使用接收页的时钟，不在两次回报间插值。另报首次回报用时和可观测毫秒数，尚无回报时不记作零延迟。

用 `--motion-kbps 2200 --motion-delay 90` 和 `--motion-kbps 1150 --motion-delay 39` 复查带宽接近视频占用时的表现。带宽参数仅对 `motion` 有效，默认 8000，范围 250–55000 kbps。分别记录每段的实际视频回调数、画面宽度和含两端边界的回调间隔。位置确认与视频回调分别统计，不能相加作为操作到画面的延迟。

`node scripts/Test-DesktopInput.js` 另以虚拟时钟覆盖 60–1000 Hz 连续采样、单次调度停顿、通道堵塞与恢复、离开画面时取消、相对触控起点和捕获中的拖动。持续移动不得积攒过期坐标或集中补发。已按下的鼠标仍需在画面外释放。

## 固定操作起点与逐帧观察

先运行 `python scripts/Test-WeakLink.py`。用独立的 `RemoteLanApi35` 和 `Build-FeedbackProbe.ps1 -Scene FullHD -TouchMarkers` 的测试程序。在 `Test-LanEmulator.py --weak-link <场景> --feedback --weak-trace` 基础上加 `--stamp-start`。原有证书错误拒绝、确认码核对和本机允许仍先完成。主机已允许输入、控制端呈现两个不同且属于本轮的 RTP 时间戳、首个编码帧已过去至少 3.5 秒，才允许开始操作。测试结束后再查 UI 的解码统计、路径和断开，避免 UI 自动化等候空闲错过限速入口。像素回读版和旧测试包不加此开关。

按发送完成时刻分组，分别记录第 4–16、20–42、44–66 秒内发出的完整画面数、对应呈现回调数和各宽度占比。回调间隔仅使用 WebView 时钟，单列最长内部间隔和超过 100 毫秒的次数。首尾未呈现的帧体现在计数里。这些是合成画面的统计，不等于物理屏幕刷新。光标位置也只来自惰性输入设备。验证未匹配样本和失败轮次。

Windows 的 `--synthetic --playout-network switches` 也支持 `--frame-trace <新的 JSON 文件>`，一并记录切档时刻、首次目标宽度、各帧耗时、按松连续性。该场景的高频操作不重复使用图案，不搭配 `--feedback-encoder`。

同一测试分别记录首次出现目标宽度的 `delay` 和最后一次操作起算的 `appliedDelay`。后者在回调宽度、实际码率档与帧率匹配且没有待处理的设置时取值。检查 10 次单独选档以及最后 6 次快速选档。若提前松键，保留失败并检查 `releases` 中的窗口失焦和客户端释放消息。Node 用 35–56 毫秒的修改间隔与 22–410 毫秒的生效回报测试不同顺序，验证连续滚动仍能推进、单独改帧率不延后。

## 无独立 STUN 或独立 STUN 失效时的首次协商和回直连

执行 `go test -race ./internal/icegather` 和 `go test -count=3 -run '^Test(Distant)?SecondAddressNATPunch$' ./apps/windows-host/lan`。模拟第一个本地地址只能访问发现服务，第二个可直连但首份 Binding 丢失。仅 STUN、仅 UDP TURN 两种配置和单向 140 ms 的 STUN 长路径均应产出两个来源的映射，双方选中直连并收到回声。另用 `node scripts/Test-ReceiverRecovery.js` 检查单地址、重复映射、掩藏地址、混合 IPv6、两个组件、迟到的中继、重启和总截止时间。

`TestDirectProbeWhenSTUNServiceStopsResponding` 在已有中继上模拟首选映射服务静默，保留不同端口的 UDP TURN。两侧仍需取得映射、建立直连并验证两条路径的数据回声。同名不同大小写、隐式和显式默认端口只保留一份新增端点。

运行 `go test ./apps/windows-host/lan -count=3 -v -run 'Test(DirectProbe|OnlyUDP|.*NATPunch|BothEndpointsGatherTURN|IPv6|AnswerPeerWithSilent|GatherProxied|TURNProxy|Handoff)'`，以及 `node scripts/Test-ReceiverHandoff.js` 和 `node scripts/Test-ReceiverRecovery.js`。核对只丢首次地址发现时能取得映射，双端仅使用 UDP TURN 且直连恢复时原中继和新直连都能收到回声。检查独立 STUN 优先、IPv6、重复地址、越界端口、强制中继、无明文降级、双对称 NAT 的中继回退及旧路径回收。首个检查不发任何流量到虚拟网络之外，静默端点用例使用本机回环。

## 0.1.57 覆盖升级与名称迁移

1. 用相同的独立测试身份和测试渠道构建上一版本与当前版本。分别测试自动安装前的暂停接收、正常接收、窗口显示与收进托盘。手动静默安装时验证程序不会自行打开。
2. 确认 Windows 只有一个当前用户安装项。对照开始菜单、桌面和登录启动选项，核对目标均为 `Remote.exe`。使用独立配置核对设备密钥文件、授权记录和自定义路径。模拟两个配置目录同时存在时，验证原件均未改动。
3. 在隔离的 API 35 模拟器安装前版，记录应用 ID 和首次安装时间。运行 `Test-ReleaseUpdateEmulator.py` 从应用内下载并经系统确认升级。等包管理器完成替换再冷启动。核对原桌面入口、标签、应用 ID、首次安装时间、签名、版本码和安装包摘要。用新旧格式链接填写同一设备 ID，检查仍需正常授权。
4. 回读签名清单，以及新旧下载名称下的 MSI 和 APK。核对签名、版本、长度和摘要，测试拒绝不受支持的文件名和同一地址内容冲突的发布。见[新版发布](BUILD_GUIDE.md#已有渠道发布下一版)。
5. 分别用前版和当前版 Windows 主机发送合成画面，运行 `Test-LanEmulator.py` 验证新版 Android 可以解析两种邀请、拒绝错误的证书指纹，并在核对、批准后直连出画，最后由 Android 断开。

## 0.1.56 弱网、控制默认值与本机授权

1. 运行 Go 测试和竞态检查。重点覆盖 `TestReceiverPressure`、`TestReceiverBacklog`、`TestSmallRepairs`、`TestStallRecoveryWithLowDelayRetransmissions` 和原有手动档位测试。检查连续缺口、重复与跳号、切路、用户限速、重新选择、码率试探失败、侧流退让和恢复。
2. 在专用只读 Android 模拟器和测试主机使用 `Test-LanEmulator.py --weak-link lan --session-ui`。验证首次键鼠、触屏、键鼠、仅观看、触屏，旋转后继续解码，主动断开。合成输入不可请求管理员权限。仅观看不能随旋转或切路变成控制。
3. 用 `Build-FeedbackProbe.ps1 -Scene FullHD -TouchMarkers` 创建带测试标记的独立程序。在合成源与惰性输入端跑 `--feedback --weak-trace`，对照 `lan`、`bucket`、`cleanbucket`、`loss8` 与长测。`bucket` 和 `cleanbucket` 允许 12500 字节突发，短时 8 Mbps，16 至 42 秒分别只允许持续 1050 和 1200 kbps，前者再叠加 0.8% 随机丢包。检查夹具实际丢包、按松完整性、未匹配帧、恢复尺寸和首个样本的时间。测试 APK 选择触屏用于绝对坐标标记，默认键鼠另用未替换默认值的界面测试验证。正式构建必须拒绝这一 APK。
4. `TestAttended` 与 `TestAssistance` 使用惰性设备测试范围、命名管道、输入限制、断开和按松清理。桌面冒烟验证复选框初始关闭、取消键鼠后复位、重复申请不继承、仅观看隐藏。真实 Windows 授权提示必须由现场用户手动处理，不在自动化中同意。现场可分别取消、批准后关闭状态窗口、测试同用户普通管理员窗口，再确认下一次密码连接仍是普通权限。不得操作 UAC、安全桌面或其他正在使用的会话。
5. 在普通权限交互用户下执行 `go test ./apps/windows-host/lan -run TestAssistanceSeparateOrdinaryProcess -count=2 -v`。两个进程都使用测试二进制，核对 Windows 实际进程号、同一用户与会话、定时读写和模拟输入端清理。`TestAttendedSuspendReleasesBeforeDisplayOrRouteChange` 另经输入管道验证拖拽和按键在暂停时先释放，暂停期间操作与旧路径的迟到移动均被丢弃，新画面确认后可继续操作。这两项测试不调用系统提权或真实输入。
6. 用 `Build-WindowsDesktop.ps1 -Smoke`、普通主机、编码器和本地信令建立隔离目录。按下方 Windows 合成用例运行 `Test-WindowsController.py --synthetic --native <目录> --signaling <本地信令程序> --playout-network bucket`，再分别替换为 `cleanbucket`、`loss8`、`clear`。仅整形测试进程的 UDP 出口。按[场景说明](LINK_TRIALS.md#0156-持续吞吐与画面积压)检查实际注入、主机按松总数与顺序、保护状态、窗口开头及结尾的冻结、恢复尺寸与手动选择。计时窗口至少 310 次画面回调、最长空档不超过 4 秒为防止长时间停帧的最低回归条件，不代表用户体验已经达标。
   - 追加 `--frame-trace <新的 JSON 文件>`，按 RTP 时间戳和宽度关联本机 WebView2 呈现回调与发送帧。关联率必须达到 99%。可用 `Build-FeedbackProbe.ps1 -EncoderOnly -Scene Native` 单独构建带图案的测试编码器，追加 `--feedback-encoder <该程序>` 后，以惰性输入收到左键松开为触发条件，显示 14 个循环编号。每次点击只在接下来 8 秒内匹配首个对应编号，覆盖率低于 80% 报错。也要同时比较覆盖率、输入次数、帧数和最长空档。
   - 点击到图案回调在同一浏览器时钟上计时。分段诊断还使用本机 QPC 与系统时钟，若测试中校时需重测。采集到发送前的耗时包括合成图案绘制、编码与管道等待。回调时间与屏幕发光存在差异。构建测试程序时使用独立目录，禁止将测试编码器、覆盖层或记录带入发布包。
   - 改用 `--playout-network switches` 验证同屏操作，路径为 55 Mbps、主机出口增加 39 毫秒。需支持 Full HD 与高刷的隔离工装。在惰性输入上按住一个键，每 120 毫秒点击一次，实际操作 WPF 三个菜单。先切换十组画质、24/30/60 FPS 与三种尺寸，再每隔 35 毫秒更改一次，共六次。核对每组稳定设置、最终 1280×720 与 60 FPS、呈现回调和主机端的按松顺序。任何中断、漏发、提前释放或最终选择错误均判失败。额外执行 `go test -race ./apps/windows-host/lan -run 'Test(ProfileScale|PinnedSize|VerifiedScale|AtomicVideoProfile|EncoderNeverMixesProfiles)'` 核对异常和超时场景。
7. 用隔离信令和 TURN 在 `Test-WindowsController.py --synthetic --restart` 后分别不加线路参数、添加 `--turn udp` 和 `--turn tcp` 及对应测试地址。模拟心跳持续中断时，在备用应答到达后继续拦截旧路探测，等对应轮次完成接管才恢复。核对阻断数、实际应答轮数、ICE 策略、显示线路和中继流量。另跑 `--recover-incumbent`，在旧路先恢复时保留原连接。
8. Android 标记测试分别使用 `--weak-link slowstart` 与 `--weak-link startgap`。两者在模拟输入端启动后均延迟 4.5 秒才放行采集。前者在首个编码帧前应有至少三次有效心跳，不能出现输入暂停。后者只在测试主机丢弃前三轮心跳回复及副本，应有且仅有一次心跳超时和一次因新探测恢复。两组都要等首帧写出才允许操作，核对设备准备、应答、首帧前后的心跳时间、完整按松、标记与主动断开。其余普通场景中的暂停仍按失败处理。
9. `python scripts/Test-NvencStream.py --encoder <本轮编码器> --prepare --independent --resolution --stable-gop` 使用合成画面，检查设备就绪后 250 毫秒内没有视频、取消与非法指令无输出、收窄可选格式、首帧和后续调节。另运行 `--software --shared-cpu`。将 `REMOTE_TEST_NVENC` 指向同一编码器后执行 `go test ./apps/windows-host/lan -run 'TestPrepar(edVideo|ationEvent)' -count=1 -v`，覆盖取消、超时、显示器或能力变化、仅一次复用和计时边界。保持真实桌面、键鼠、隐私屏测试关闭。桌面界面回归要验证未知状态和越界耗时不进入诊断。

10. 运行 `TestReliableHeartbeatBeforeJitterCrossesDeadline`。第 1002 毫秒收到有效回复，丢掉下一轮，第 3001 毫秒就要同时发送可靠副本。第 3030 毫秒收到回复，重复回包不能延长有效期。第 4003 毫秒仍可用。再丢掉两个通道的回复，第 6030 毫秒必须暂停。另重复运行 `TestPairedPeersTransmitH264/input_recovery`，验证真实数据通道中丢无序回包、可靠备用、双路失联、输入重新同步和旧事件失效。

## 0.1.55 视频兼容、线路和手动画质

1. 运行 `node scripts/Test-ReceiverRecovery.js`。分别让引擎接受、拒绝一次至三次本地视频描述，检查旧连接已关闭、每次使用新的 PeerConnection、最多发出一份提议，兼容模式不声明可选格式，切路保留协商方式。测试关闭、权限拒绝、缺少格式选择 API 以及手机仅观看。隔离 APK 可在首次建立本地描述时注入同一媒体错误，用 API 35 运行 `Test-LanEmulator.py --diagnostics --expect-path direct`。核对错误证书拒绝、授权码、首帧、断开后报告和清除。严禁在正式包保留注入。
2. 在隔离虚拟网络执行 `go test ./apps/windows-host/lan -count=3 -run 'TestDelayedNATPunch|TestMixedNATPunch|TestBothEndpointsGatherTURN|TestHostLeg'`，核对有映射、双侧 TURN、永久受限、延迟检查、恢复直连期间新旧通道均有回声。执行 `node scripts/Test-ReceiverStats.js` 和 `node scripts/Test-ReceiverHandoff.js`，覆盖迟到的统计、过期或错连接提示、锁定中继、受损中继、无 NACK、连续拖动、重试耗尽与超时。
3. 用 Windows 合成测试分别执行 `--manual-route --turn udp`、`--manual-route --turn tcp` 和 `--recover-incumbent`。同下节配置隔离主机及 TURN。核验首次可比较样本后的自然等待、真实预备连接、双向回声、按松和有序回执。断开后校验最后线路，验证 100 条最长记录、越界和未知状态过滤，确认只保存有界数值与固定状态。
4. 运行 `go test ./apps/windows-host/lan -run 'TestPinned|TestAllPinned|TestAutomaticDetail|TestPacedSmall|TestSmallPicture|TestSmallRepairs|TestVerifiedScale|TestBudgetPreserves|TestPicture'`。覆盖全自动、手动档、限速覆盖关系、近期大帧、暂时降档、过期与切路重置。用同一条估值反复刷新、在阈值两侧波动，检查不会往返调整。模拟收包时间合并，验证低速时不会误判带宽恢复，恢复后能形成新估值。保护触发、解除时只允许同一采集流程内预期的自动变化保持控制，手动改尺寸或无回执时仍需释放。
5. 按[隔离对照](LINK_TRIALS.md#0155-视频兼容与选路复测)分别记录解码为零的窗口、画面回调间隔、累计卡顿、输入配对与回报、匹配覆盖率、受限时实际宽高和解除后恢复时间。比较不同目标帧率时固定文字切换的时间间隔。保持包含未匹配样本的分母，缺测不计成零延迟。
6. 用 `go test ./apps/windows-host/lan -run 'TestCompact|TestNarrowStart|TestAutomaticCompact'` 验证紧急小图需要本机声明、有效尺寸、拥塞证据和新反馈。检查四片 H.264 的数据重组、首尾标志、间隔、正常尺寸和多片帧。在同一正式编码器上分别运行 `Test-NvencStream.py --resolution`、`Test-NvencStream.py --software`，验证缩至 360p 再回到 1080p 时首个访问单元内的 IDR、SPS、PPS 和真实尺寸。与未请求紧急小图的路径对照。
7. 在专用 Android 模拟器上，用下节的合成主机分别运行 `Test-LanEmulator.py --weak-link loss1 --weak-trace` 与 `--weak-link loss8 --weak-trace`，传入本地测试网卡的 `--listen` 和合成画面编码器。主机出口附加 42 ms，排队上限 1200 ms。在第 16 至 42 秒从 15 Mbps 限至 1 或 8 Mbps，按数据报随机丢弃 4%，第 24 和 36 秒各一秒提高到 17.9%。独立检查两段峰值和普通区间确实有随机丢包、接收端持续解码、主机按松严格配对，以及恢复后画面是否继续增长。这里沿用移动端 70 秒标准时序，另参见 [Windows 的长限速对照](LINK_TRIALS.md#随机丢包叠加短时高丢包)。

## 0.1.54 稳定性、画质和跨端交接

1. Go 全量、竞态和静态检查分别执行 `go test -count=1 ./...`、`go test -race -count=1 ./...`、`go vet ./...`。用 Node 运行 `scripts/Test-*.js`。重点看连续 96 条合法输入、错误同步、旧通道迟到消息、聚合反馈、弱网包列、纠错预算、双侧中继、输入释放和暂时无法预热的地址变更。使用带有 144 FPS、扩展码率、真彩和小尺寸的采集探针运行 NVENC WebRTC 与文字测量。
2. Windows 使用 `Build-WindowsDesktop.ps1 -Smoke` 及 `Test-WindowsController.py --synthetic`，指定隔离原生目录和临时信令程序。分别追加 `--wall`、`--preview`、`--files`、`--files --large-file`、`--files --file-network deep`、`--color`、`--av1`、`--restart`、`--recover-incumbent`。最后一项分别在备用应答迟到和备用首帧已解码时让旧路恢复，要求原连接能继续使用，信令轮次只消费一次。用本地 TURN 夹具分别验证 `--turn udp` 和 `--turn tcp` 下的重启、`--manual-route` 及回直连。核对一台主机一个有效控制者，备用连接可拒绝、旧路输入失效、故障时主动释放，断开后无残留画面、无临时文件。自动切路前按住测试键，直到新画面与回声就绪至少 240 ms 后才松开。夹具在收到松键后丢弃第一份有序输入回执。检查模拟主机收到完整按松，随后收到同一标记的重试，才暂停旧线路。给 `--synthetic --manual-route --turn udp` 另加 `--route-network long`，分别带和不带 `--sequential-sync`，对比同一合成出口下的有序同步回声、授权和可用时刻。只有测试夹具改变能力声明及输出排队。
3. Android 仅在专用测试模拟器上运行 `Test-IceRecovery.py --synthetic` 和 `--synthetic --manual-route`，真实点击线路菜单，主机接收端使用惰性输入。移动画面反馈测试使用 `Build-FeedbackProbe.ps1`、对应的测试采集器、`Test-LanEmulator.py --weak-link <场景> --feedback --weak-trace`。用同一 RTP 时间戳配对输入标识和呈现，未配对样本单列，不能当成零延迟。发布包禁止加入这些测试替换。
4. 在已获授权的真实手机上分别记录蜂窝、Wi-Fi、从蜂窝转 Wi-Fi 时的点击、画面和实际线路。区分用户主观反馈、受控端收到事件、画面进入解码器、显示回调和外部相机实测。分项记录[连接回归](LINK_TRIALS.md)。
5. 对支持 AV1 的 Windows 组合，给 `Test-WindowsController.py --synthetic` 加 `--av1`，分别验证接收统计、手动恢复 H.264、拦下呈现确认后的回退。与 `--manual-route --turn udp` 及 `--manual-route --turn tcp` 合用，检查预热后仍绑定正确编码。给 `Test-NvencTextQuality.py` 指定同一个生产采集器作两份输入、指定 FFmpeg 并传 `--av1 --motion`，按首帧和总字节量、同一灰度区域分帧比较。
   - H.265 另跑 `--hevc --motion`。分别给两种编码追加 `--ceiling-kbps 1500`，再用 `--recovery` 验证 4K 传输中请求降速、刷新、恢复的连续 100 帧，核对文字画质能恢复。为测试进程设置 `REMOTE_TEST_NVENC` 和 `REMOTE_TEST_HEVC_FFMPEG` 指向生产采集器和本机 FFmpeg，运行 `go test -v -count=1 ./apps/windows-host/lan -run HEVC`。确认 `TestNVENCHEVCWebRTC` 没有跳过，两个尺寸都完成 H.264 → HEVC → H.264，实际接收的 HEVC 经独立解码器还原 12 帧。验证接收器未声明能力时不出现选项。支持的真机还需验证实际显示、功耗与切路。
6. Android 线路分段可用 `Build-FeedbackProbe.ps1 -AndroidOnly -RouteTiming`。安装测试副本后，在第 3 项加 `--route tcp --route-rounds 3` 或 `--route udp --route-rounds 3`，记录每次往返的主机暂停至启用时间，并查看 `RemoteRoute` 的相对时间。两边时钟分别计算。UI 自动化轮询时长不能当作线路切换时长。检查延迟清理、仅观看、主动断开和迟到消息。使用 Node 复核预备线路只有一帧、重复帧、时间戳回绕、迟到回声和停顿超过 750 ms 时的交接。Go 的 `TestHandoffInputRequiresBothProofs` 和 `TestOnlyCommittedRouteCanControl` 检查回执早到、丢失、过期、再次中断与旧端兼容。
7. 在指定的隔离模拟器上给 `Test-LanEmulator.py` 传 `--synthetic-files --files`，另用 `--synthetic-files --withhold-files`。只选夹具生成的测试文件。核对双向文件名、长度、摘要、逐次授权、未授权无入口，以及结束后删除临时文件。
8. 用第 3 项的反馈夹具分别运行 `--weak-link return`、`duplex`、`blackout`、`roam`。仅对夹具套接字双向整形，查看 `Return path` 确实承载并丢弃了回程包。校验操作顺序、松键数量、可归因的画面和心跳。两端全断 4.5 秒时不要注入新输入。可对 `roam` 追加 `--weak-seconds 600` 检查多轮带宽变化与丢包。
9. 运行 `go test ./apps/windows-host/lan -run 'TestTransferSnapshotSharing|TestFile'`，再走 Windows 合成环境的文件测试。检查 ZIP 清单、隐藏项未出现在包中、PNG 像素、连续两份小文件的接收、拒绝后停止排队、同名目标未覆盖。普通本地文件保留标准共享语义，临时 ZIP 或 PNG 的生命周期不超过发送操作。
10. 运行 `go test ./apps/windows-host/lan -run 'TestSinglePacketTap|TestRefusedBatch|TestInputBackpressure|TestPairedPeersTransmitH264'` 与 `node scripts/Test-DesktopInput.js`。检查老主机按松分发、完成轻点合并、真实拖动保持、同步后不重放、零送达与部分送达的不同处理。用第 3 项的 `--weak-link ackgap` 在回程间隔丢弃 12 个 DTLS 数据报。核对按下和松开的先后及间隔，区分输入晚到、回调晚到和无独立匹配帧。该夹具不解读 DTLS 负载。
11. 运行 `go test ./apps/windows-host/lan -run 'Proxy|TestCheckSignalingNetwork'`。在第 2 项的独立信令下核对 `-network-check` 返回值。验证直连、免认证 HTTP、SOCKS5、超大响应、错误证书、拒绝代理、TURN 目的地限制及 TURNS 握手。代理只用于指定流量，不能因代理失败改为跳过证书核验。
12. 仅在临时创建的 API 35 空白 RemoteLanApi35 上执行 `Test-IceRecovery.py --synthetic --wifi-roam --route udp` 或 `--route tcp`，沿用本地信令、TURN 及私网测试地址。开始前要求已连模拟器 AndroidWifi，移动数据开启。脚本切换虚拟 Wi-Fi，并在退出时恢复开关。检查默认网络标识、网络类型、画面推进、授权与单次按松。两种网络都由同一测试机提供，不能模拟运营商的 NAT、DNS 和路由。
13. 仅针对专用空白模拟器，在 `Build-ShareFixture.ps1` 的测试目录运行 `Test-AndroidSharing.py --modes windows-audio windows`。指定隔离信令、TURN、FFmpeg 和桌面 Smoke 目录。双模拟器再测 `webview-audio webview`。用 `deny-sound` 在专用测试包拒绝系统录音权限，要求仍能解码视频。检查系统许可、双方分别同意、观看端关闭再开启、发送端撤销后不再能开启、投影仍有效、下一轮默认无声。不得用真实终端自动授权。
14. 用 `TestCaptureClockIsLocalAndOptIn`、`Test-DesktopInput.js` 及第 2、3 项的真实浏览器核对点击计时。覆盖旧管道、无授权、无变化画面、变化先于点击、回调先于回执、跳过目标帧、时间戳回绕、过期或切路后到达。按输入总量、主机按松、首帧命中、后续帧匹配和合成场景独立标记分别统计。诊断回执缺失时仍须继续正常传输。

反馈包默认读取视频回调的 RTP 时间戳，`Answer to first video callback` 在控制端单调时钟内从提交有效应答至首次带 RTP 时间戳的视频回调。它不含信令等待、人工授权及屏幕刷新。先查看 `WebView presentation timestamps matched` 的比例再解释回调统计。循环弱网同时统计所有降速段与所有突发丢包段，模拟输入设备必须逐次按松交替。正式包不提供这些诊断接口。

同一版本的每轮输出单独保存为 UTF-8 文件，再用 `python scripts/Summarize-LinkTrials.py <文件1> <文件2>` 汇总 `--feedback --weak-trace` 的逐次测量。汇总器拒绝重复文件、缺失的记录和不一致的计数。明确标注未匹配的画面，失败的测试不要从结果中删除。

## 0.1.53 弱网直连

1. 执行 `go test ./apps/windows-host/lan -run 'TestDelivery|TestFramePacing|TestBudgetPreserves|TestLongRTTStill|TestSuddenSlowdown|TestEstablishedStream' -count=5`。核对协商后的扩展、序号回绕、缺失和合并的反馈、单次调度停顿、限速及恢复、换路重置、手选保护和取消等待。全量复跑 `go test -count=1 ./...`、`go test -race -count=1 ./...` 及 `go vet ./...`。
2. 用 Node 分别执行 `scripts/Test-ReceiverStats.js`、`scripts/Test-ReceiverRecovery.js` 和 `scripts/Test-DesktopInput.js`。验证最近最低值的过期与换路重置、保留当前 RTT、播放偏好的进入与退出、失去控制后恢复自适应播放。
3. 在装有 NVENC 的 Windows 上执行 `python scripts/Test-NvencStream.py --encoder <采集器> --idle --independent --stable-gop --resolution --slow-pipe`。检查运动文字的 1 Mbps 目标与解除上限，稳定静止刷新、主动 IDR 以及慢读时钟。另测 `--software --shared-cpu --slow-pipe`。用 `Test-NvencTextQuality.py <前版本> <本版本> --ffmpeg <路径>` 及追加 `--motion` 比较同档文字细节。
4. 在专用 Android 模拟器上使用合成文字与虚拟键鼠，正常审批后确认直连。仅对测试进程的 UDP 出站流量施加限速和排队，按[实测条件](PERFORMANCE.md#0153-弱网直连实测)比较静止、变化、突降、恢复各阶段。分开记录队列、ICE RTT、心跳和播放缓冲。观察前台 Wi-Fi 锁、切换默认网络和断开后的释放。正式发布包不得包含限速、虚拟输入或采样插桩。
5. 真机异地复测时双方升级后重连，选择「全部自动」。在静止桌面十秒、滚动文字二十秒、再静止十秒三个阶段，记录当前与近 30 秒最低 RTT、路径、视频码率、重传、缓冲及分辨率。复测 Wi-Fi 与蜂窝，不收集账号、设备号或地址。

## Windows 连接请求按钮

运行 `Build-WindowsDesktop.ps1 -Smoke`，在独立目录启动测试程序。使用四项权限的申请，分别布置 624×461、784×521 和 624×400 三种客户区。核对顶部的八位核对码和滚至底部的文件权限可见。「拒绝」和「允许连接」上、中、下三个位置均应命中对应按钮或其子控件。下一次申请应回到核对码，既有权限默认值和一次性授权语义保持不变。另测一项和三项权限及较长的设备名称。

## 0.1.51 直连、拥塞与点击

1. `go test ./apps/windows-host/lan -run 'TestDelayedNATPunch|TestMixedNATPunch|TestDirectOfferGuards' -count=5 -v` 在两个独立端口受限 NAT 间模拟 2.3 秒阻断与应答延迟、首 550 ms 只能中继、直连持续中断。STUN 不受影响。检查数据通道确实打开，前两组直连，第三组走 TURN。再查单端对称 NAT 和地址过滤组合的两个方向及双端对称 NAT。用 `Test-IceRecovery.py` 在专用 AVD 做两轮端口替换、TURN UDP 和 TURN TCP 兜底。
2. 用 `node scripts/Test-ReceiverRecovery.js` 检查中继补入、旧应答丢弃、无帧拥塞和最高档组合。Go 回放覆盖排队先兆、长 RTT、严重丢包、手动档、恢复和换路重置。专用 AVD 的 `Test-LanEmulator.py --quality --quality-loss` 检查独立选档、最高与自动预设，以及真实 UDP 丢包。
3. 在本机空闲且获准移动光标时，令 `REMOTE_TEST_NVENC` 指向采集器，设 `REMOTE_TEST_POINTER=1`，执行 `go test ./apps/windows-host/lan -run TestWindowsMixedDPICursorRoundTrip -v -count=1`。逐屏检查 4 个坐标和负原点。用例会短暂移动光标并恢复，期间不要触碰鼠标。
4. 在同一隔离 AVD 用 `Test-LanEmulator.py --desktop --control` 及追加 `--virtual-input` 两组测试。核对相对滑动、可轮询的触屏点击、短拖动与抬键、仅观看、双击可编辑控件、虚拟键映射和长按右键。关闭目标必须是独立表单，先确认 `WM_NCHITTEST` 返回 `HTCLOSE`。按下期间强制结束控制端应自动释放。
5. `python scripts/Test-NvencStream.py --qhd120 --uhd120 --qhd60 --uhd60` 检查测试图 SPS、尺寸、最高档及实际输出。设置 `REMOTE_TEST_NVENC` 后执行 `go test ./apps/windows-host/lan -run 'TestNVENC.*WebRTC|TestQuadHD120Requires' -count=1 -v`，检查协商、帧率和时间戳。在高刷真机分别验证 1440p120、1600p120 和 4K120 声明，核对实际解码帧率与过载回落。首选分辨率时重新连接应维持最高 60 FPS。

## 会话隐私屏

1. 先执行 `go test ./apps/windows-host/lan -run TestPrivacy` 和 `node scripts/Test-DesktopInput.js`。检查未获授权、等待输入同步、失联、畸形消息和已取消的会话均不能开启。确认超时只查询一次，不重放开启请求，原来已开启的隐私屏在短时换路和画质调节期间保持。
2. 在有人看护的空闲 Windows 10 2004 或更新系统上，临时设置 `REMOTE_TEST_PRIVACY=1`，运行 `go test ./apps/windows-host/lan -run TestWindowsPrivacy -v -count=1` 后清除该变量。测试会短暂遮挡所有显示器。确认本机退出、断开按钮未被盖住，退出后本次会话不能再开，断开后窗口消失。
3. 在专用环境分别给 `Test-LanEmulator.py --desktop` 和 `Test-WindowsController.py --restart` 追加 `--privacy`。两端只在已有键鼠权限且收到主机状态时显示开关。核对远程开启和关闭、远端画面持续解码、本机退出后禁止再开、重连后状态同步。在本机另测 `Ctrl+Alt+Shift+P`、仅观看、结束连接、显示器热插拔。状态未确认或失效时不可提示已开启。

## 0.1.51 跨版本验证

1. 先验证 0.1.50 的 MSI 摘要，从中提取主机和编码器，用 0.1.51 正式 APK 在专用 AVD 运行 `Test-LanEmulator.py --expect-path direct`。核对错误证书拒绝、双方批准码一致、解码和主动断开。
2. 反方向用 0.1.50 的桌面测试程序、配套本机信令客户端及接收资源，连接当前主机。隔离信令、身份和接收目录，只批准观看，观察 15 秒解码并核对断开后恢复在线。旧版接收页未收到键鼠权限时不得发送输入。
3. 在两端均为最新版后再测会话隐私屏与新的最高画质组合。生产试用信令联调用专属测试身份，使用手机端连接时只在专用模拟器限制 UDP，测试后恢复防火墙和显示设置。
4. 正式 APK 在专用模拟器用 `Test-LanEmulator.py --desktop --expect-path direct --session-ui --virtual-ui` 复测三种模式、虚拟键鼠、状态信息、软键盘和旋转。检查进入和退出仅观看时的可用按钮。旋转测试结束后，脚本对原方向和自动旋转设置连续核对两次。若临时调整了模拟器分辨率，复原尺寸后再次核对这两项设置。

## 试用服务器迁移

1. 使用只读副本检查 bbolt 页和各索引。逐条比对旧账号、设备、九位设备号及自动登记。已记住的登录续期后，确认密钥索引、账号及控制端相同，允许有效期向后延长。核对切换期间的新增或撤销。
2. 由 `Build-WindowsDesktop.ps1 -Smoke` 传入本次 `-SignalOriginFile`、`-SignalCertificate`、`-SignalMigrationFile`。运行 `Remote.DesktopSmoke.exe <隔离目录> --signal-migration`。覆盖旧渠道、不同地址、不同证书、已有新凭证和原证书文件被改写。检查迁移前后权限、原配置和受保护的登记记录。
3. 分别从旧、新更新站下载清单和安装包。逐站检查 TLS 身份、签名、版本、长度、摘要及签发原件。测试 Windows 闲时更新和隔离 Android 应用内更新。重启后核对信令目标及版本检查地址。小屏列表超出可视区域时滚动到错误提示，或临时扩大隔离模拟器高度，结束后恢复。
4. 通过公网信令取得短期 TURN 凭证。强制两端 Pion 分别走 UDP 和 TCP，中继数据通道消息及 H.264 RTP。用 `Test-SavedDeviceEmulator.py --automatic --relay-udp-port 3478` 配合新信令参数复验直连、UDP 中继、拒绝错误密码、仅观看批准、断开和原 ID 重连。

## 双端直连、换路和纯 CPU 兼容性

使用独立目录和专用测试设备。一次只运行一个桌面、编码或模拟器集成场景，避免测试夹具抢占鼠标、GPU 或同一份应用数据。Windows 侧需要 Release 编码器、主机、音频进程和 `Build-WindowsDesktop.ps1 -Smoke`。另外构建 `remote-signaling.exe` 与[测试 TURN](BUILD_GUIDE.md#在模拟器验证-turn-兜底)。故障注入可执行文件始终与发行制品分开。

1. 运行 `go test -count=1 ./...`、`go vet ./...`、`go test -race -count=1 ./apps/windows-host/lan ./internal/rendezvous ./server/signaling` 和下节三组 Node 测试。覆盖静默 TURN 下的主机直连、证书和身份错误、同轮次重试、可靠暂停、旧回调、快速滚动、过载反馈、空的 DXGI 输出和首帧中断。确认旧控制端和旧主机都能接收对方支持的反馈格式。
2. 运行 `python scripts/Test-WindowsController.py --native <目录> --signaling <测试信令> --restart --measure`。先核对仅观看的权限，再用密码授权控制。测试主动丢弃心跳，在原会话核对重协商、输入同步、真实解码尺寸、鼠标像素、点击和键入，最后验证已存授权。加 `--address <本机私有IPv4> --relay <测试中继> --turn udp` 或 `--turn tcp` 验证直连转中继。记录三次首个视频报告、24 次鼠标动作到系统指针和解码画面的时长，以及五秒运动窗口的解码帧率、掉帧、解码和抖动缓冲。`--observe 180` 在仅观看阶段逐秒核对同一连接、权限与解码进展，支持最长 600 秒。
3. 分别用默认设置、`REMOTE_VIDEO_MF=1`、`REMOTE_VIDEO_SOFTWARE=1` 和 `REMOTE_VIDEO_GDI=1` 运行桌面测试。每次只在测试进程内设置一个变量。核实实际选中的后端。CMake 单独构建 `remote-stream-fixture` 后先运行 `--test-scale`，再在独立测试目录以该程序代替编码器。用 `Test-WindowsController.py --fail-encoders --measure` 核对 NVENC、MF 硬编和软件的顺序。用 `--uhd120 --freeze-after-first --observe 600` 检查 4K 测试图首帧后故障恢复。强制 GDI 时用 `--freeze-after-first --observe 180` 验证自动档下的实际桌面。记录最低一秒帧率、掉帧及最终尺寸。这些模拟不能替代实体显卡兼容测试。
4. 在普通交互桌面运行 `python scripts/Test-GdiStream.py --motion`，记录 15/24/30 FPS 的实际帧率。在 `Test-EncodedCursor.py` 提供编码器与 FFmpeg 后加 `--gdi`，再加 `--text-cursor` 复测插入光标。检查屏幕消失时等待原屏、几何变化后结束，锁屏及安全桌面不传输画面、不注入输入。
5. 仅在专用 `RemoteLanApi35` 模拟器运行 `python scripts/Test-IceRecovery.py --address <本机私有IPv4> --native <目录> --signaling <测试信令> --relay <测试中继> --route all`。测试使用临时证书与短期凭据，依次验证换端口直连、TURN UDP 和 TURN TCP。再运行局域网 `Test-LanEmulator.py` 的 `--deny-session`、`--loss-seconds 7`、`--loss-seconds 25`、`--quality --quality-loss`、`--resolution --resolution-loss --expected-max-size 2560x1600` 与 `--mouse-latency --fixed-video`。区分应用日志计时、界面轮询和包含 ADB 读回的测量。

`--measure` 的指针到达时间包含 WebView2 调试接口派发与独立线程采样。视频回调从页面收到移动事件开始，以第一幅同时看到新光标、原位置已清空的帧为准。另记包含调试接口和像素读回的时长。三项不能相加，也不能代替两台设备的高帧率相机测量。

## 跨设备编码和弱网恢复

- 运行 `go test -count=1 ./...` 和 `go vet ./...`。重点检查首帧写到一半卡死、慢传输、重复计时、编码过载、起播缓冲、弱网恢复时分辨率与码率同时上升、手动高帧率救援、临时信令故障及 TURN 传输。另运行 `node scripts/Test-ReceiverRecovery.js`、`node scripts/Test-ReceiverStats.js`、`node scripts/Test-DesktopInput.js`。
- 构建编码器和测试夹具后，分别运行 `python scripts/Test-NvencStream.py --slow-pipe --pipe-jitter --independent --qhd60 --uhd60` 和 `python scripts/Test-NvencStream.py --slow-pipe --software`。慢读管道时比较墙钟与视频时间。`--pipe-jitter` 还在 4K60 下插入八次短暂停顿，用 RMA7 的本机计数器直接比对媒体时间与采集时间，避免把读管道的时间当作采集时间。`remote-probe` 在编译时检查短停顿、持续堵塞、静止、舍入和旧协议的固定时序。
- 使用隔离环境执行 `Test-WindowsController.py --uhd120 --freeze-after-first`，仅将测试夹具放在专用目录。分别测试 NVENC、Intel/AMD 硬编及 `REMOTE_VIDEO_SOFTWARE=1`，记录实际选中的编码器、控制端解码方式、首帧恢复与实测帧率。用真实桌面和高刷新 Android 复查持续负载。
- 在 2560×1600 显示器上，按下文步骤单独运行 `--qhd1600 --clear-60` 场景，实测清晰档的 60 和 30 FPS。另跑 `--resolution --resolution-loss`，恢复全尺寸后还要在 35 秒内看到清晰档、正解码帧率与递增帧号，再确认两个生效档。保留信令和实际媒体路径、注入前及撤销后的丢包和缓冲记录。

## 公网切画质与解码恢复

- `node scripts/Test-ReceiverRecovery.js` 回放心跳已恢复但解码帧号不动、手动锁档后正在等待新尺寸确认的状态。Go 测试 `TestPinnedQualityRecoversAfterDecoderStall` 验证保持手动分辨率、临时降低发送负载和逐档恢复；`TestStableLongRTTCanRestoreDesktopDetail` 回放 320 ms 稳定 RTT。
- 对具有固定协商上限的测试设备，运行 `Test-LanEmulator.py --resolution --resolution-loss --expected-max-size 2560x1600` 并提供当前主机和编码器。起播帧可能只有最高分辨率的一半。记录切换前后的解码帧号、丢包规则命中数，以及撤销限流后的恢复情况。

## Windows CI 回归

- 共享跑机运行 `python scripts/Test-NvencStream.py --software --shared-cpu`。核对 1080p 码流尺寸、60 FPS 档和连续 180 帧，再在同一分辨率切到 30 FPS 并测量 90 帧。两个档位都检查帧率上限，60 档实际吞吐量必须超过 30 档上限（31.2 FPS），切回后必须实际减速。固定性能机器运行 `--software`，1080p60 的验收区间仍为 55.2–62.4 FPS。
- `Test-WindowsInstaller.ps1` 用发布文件生成隔离的 MSI，验证安装、升级、修复和卸载。若仓库的 `out` 是目录联接，测试使用实际目标目录，避免安装服务拒绝访问日志或包。更新 WebView2 等随包依赖时，同步检查 MSI 测试输入和 `remote-windows-lan` 工作流产物清单。

| 类别 | 执行场景 |
| --- | --- |
| 构建与静态检查 | Windows Release、Android APK、Go 服务及容器构建，格式、漏洞扫描及产物签名校验 |
| 授权与协议 | 未授权连接、过期/重放、设备撤销、输入边界、断连释放、剪贴板和文件权限、TURN 滥用限额 |
| 真机与兼容性 | Windows 10/11，集成/独立显卡，不同 Android SoC，横竖屏、后台切换、分辨率与 DPI 变化、多屏及设备丢失 |
| 网络 | 同一和不同 LAN、家庭/校园网络、移动数据、IPv4/IPv6、CGNAT、UDP 受限、高延迟、丢包、低带宽、断网与网络切换 |
| 体验 | 办公、小字号编程、网页、视频、高动态游戏、触屏和外设反馈 |
| 稳定性 | 持续 24 小时并采集内存、CPU/GPU、功耗、帧率、码率和断开恢复记录 |

区分构建、测试输入、播放、真实硬件端到端测试。未执行的项目保留待验收状态。


## 非 NVIDIA 全高清与无鼠标被控端

- `Test-NvencStream.py --encoder <编码器> --software` 覆盖 1080p60 高清码率档、三档动态尺寸与关键帧，以及未协商 Full HD 的 Level 3.1 路径。以 `REMOTE_VIDEO_SOFTWARE=1` 运行 `Test-LanEmulator.py --listen <局域网地址:端口> --desktop --desktop-events --full-hd60 --expect-path direct`，记录控制端实际解码帧率。
- 单独构建 CMake 目标 `remote-mouseless-fixture`。该测试编码器模拟无鼠标、隐藏指针、无形状句柄和无 DXGI 指针数据。运行 `Test-EncodedCursor.py --encoder <测试编码器> --ffmpeg <FFmpeg> --software` 核对连接前已静止的指针以及随后移动的新旧位置。将其作为隔离自检目录的 `remote-nvenc-probe.exe` 运行 `Test-WindowsController.py`，核对 WebView2 解码像素和鼠标点击。标准发行包只包含生产编码器。

## 公网切档与软件编码

- 在 Windows 交互桌面运行 `Test-NvencStream.py --encoder <编码器> --independent --resolution`。确认相邻码率和帧率切换后首帧仍为预测帧，分辨率切换后首帧包含 IDR、SPS 和 PPS。追加 `--software` 覆盖系统 H.264 三档与旧版固定尺寸协议。
- `go test ./apps/windows-host/lan` 和 `node scripts/Test-ReceiverRecovery.js` 验证控制通道积压、新标记覆盖旧标记、时间戳回绕及呈现确认重试。
- 在隔离 API 35 模拟器运行 `Test-LanEmulator.py --listen <局域网地址:端口> --desktop --desktop-events --resolution --resolution-loss --expect-path direct`。设置 `REMOTE_VIDEO_SOFTWARE=1` 可测试软件编码。核对手动切档后解码帧号增长、8% 随机 UDP 丢包时仍能切换，以及撤销丢包后自动回到初始分辨率。

## Phase 0 复现顺序

1. 在 Windows 运行 Release 构建和 MP4 编解码测试。用正常交互会话运行 DXGI 采集，并记录 GPU、驱动、分辨率和工作负载。
2. 在 Android 真机安装验证 APK。选取 Windows 生成的 90 帧片段，观察连续画面，确认硬件解码器名称与输出帧数；切换前后台并重新验证。
3. 在 Edge 或 Chromium 运行回环，分别记录默认编解码器和强制 H.264。确认收到实际帧、候选路径和回显。
4. 在设备集成后执行两设备 LAN 测试，区分数据通道回显、画面端到端和输入反馈延迟。

[命令及预期结果](BUILD_GUIDE.md)

## Phase 1 模拟器验证

- 在独立 `RemoteLanApi35` AVD 上执行 [局域网测试](BUILD_GUIDE.md#局域网观看与键鼠)。验证错误证书被拒绝、双方确认码相同、主机批准后出现非零 H.264 解码帧数，以及 Android 请求断开后 Windows 进程退出。
- 通过应用文件选择器打开 90 帧 Windows H.264 测试 MP4，记录模拟器解码组件及实际提交到 Surface 的帧数。真机硬解和实体网络测量独立记录。

### 控制与断线释放

对隔离 `RemoteLanApi35` 模拟器，执行 `scripts/Test-LanEmulator.py --desktop` 和 `--desktop --control`。分别验证 `allow` 与 `control` 的差异。控制测试启动专用 Windows 窗口，验证状态窗口可见、模拟器点击与预期文字抵达，再在鼠标仍按下时强制终止 Android 进程，确认宿主收到鼠标抬起并退出。Go Pion 测试验证可靠键盘释放、错误权限拒绝及陈旧移动包丢弃。

## Phase 2 跨网信令与中继

- 在隔离模拟器上执行 [跨网邀请测试](BUILD_GUIDE.md#在模拟器验证跨网邀请)，核对证书指纹检查、核对码、授权后的 H.264 解码和主动断开。
- 在仓库根目录运行 `go test -count=1 ./internal/rendezvous ./server/signaling`，验证密文篡改、越权、重放和到期。TURN 用例使用信令生成的两种角色凭证、强制两个 Pion 端仅选中继并核对实际数据回传。
- 跨网验证追加 `--device-dir <新的本机目录> --pair-device`，检查首次绑定。保留同一目录并省略 `--pair-device` 再执行一次，确认应用进程重启后识别原设备。用 Windows 主机的 `-list-devices` 找到测试控制设备 ID，通过 `-forget-device <ID>` 撤销，再执行一次并追加 `--expect-revoked`。在 Android 连接页的「已绑定设备」中解除该测试主机绑定并检查列表状态。
- 部署测试信令和 Coturn 后，将 Windows 与 Android 分别接入独立网络，记录连接所选候选类型、网络协议、首帧时间和 TCP/TLS 兜底行为。

## 账号和在线设备

- 运行 `go test -race -count=1 ./server/signaling ./internal/rendezvous`。验证登录限速、账号隔离、登录和在线过期、数据库关闭重开、设备移除后心跳和会合失效。
- 按 [账号验证步骤](BUILD_GUIDE.md#使用账号查看在线设备) 在模拟器完成注册和登录。先查看新登记设备离线，再启动该 Windows 主机观测在线。从主机复制邀请，核对后批准并检查实际 H.264 播放。主机退出后核查离线，删除测试设备后确认原凭证失效。
- 完成首次绑定后，使用 `-directory` 启动同一 Windows 主机。从设备列表点击连接，确认两端显示相同核对码，再批准并检查 H.264 解码。Android 断开后保持原 Windows 进程，第二次从设备列表发起连接并在 Windows 拒绝，核查 Android 显示主机拒绝。

## 临时断网恢复

- 使用已有的 `RemoteLanApi35` 测试虚拟机和 LAN 观察会话。向 `scripts/Test-LanEmulator.py` 追加 `--loss-seconds 7`，脚本只临时丢弃该虚拟机与测试 Windows 主机之间的 UDP。核查中断状态、屏幕重新解码和 Android 手动断开。
- 使用同一命令和 `--loss-seconds 26` 验证恢复时间用尽时自动结束已批准会话。脚本在两种情况下都清除自己添加的测试规则。
- Go 双端 Pion 测试停止再恢复会话心跳，验证 Windows 释放当前持有的按键，丢弃屏蔽期间排队的输入，并在有序同步后再次接收输入。

## 跨网会合后的 ICE Restart

- 使用隔离模拟器连接本机 HTTPS 信令和 Windows 主机，运行 `scripts/Test-LanEmulator.py --signal <HTTPS地址> --signal-ca <测试证书> --desktop --expect-path direct --restart-ports`。脚本两次屏蔽当前 Windows 测试进程的 IPv4 UDP 端口，在两轮原端口都保持屏蔽的情况下，核对主机收到新心跳、模拟器继续通过直连解码、仅观看授权仍然生效，最后清除测试规则。
- Go HTTPS 集成测试覆盖主机租约、角色、重放、跨轮密文拒绝以及会合到期。真实网络验收分别记录公网直连、TURN UDP 和 TURN TCP/TLS，以及 Android Wi-Fi 与移动数据切换。 [构建指南](BUILD_GUIDE.md)

## TURN 中继兜底

- 用独立的本机 TURN 测试进程和短期信令凭证启动会话。先等待 Android 在 Windows 对照核对码并批准后显示直连 H.264 画面。
- 在 `RemoteLanApi35` 内封堵到该 Windows 测试进程 IPv4 地址的直连 UDP。UDP 用例保留测试 TURN 监听端口，TCP 用例保持该地址的 UDP 封堵。旧路径继续封堵时，连续读取两次增加的解码帧数，要求状态栏显示预期的 `中继 UDP` 或 `中继 TCP`，且仅观看权限依然生效。Android 主动断开后检查 Windows 正常退出，脚本清理测试规则。
- 在实际部署环境另测 Coturn、TURN TLS 及两端跨公网的可达性。 [复现命令](BUILD_GUIDE.md#在模拟器验证-turn-兜底)

## Windows 图形被控端

- `./scripts/Build-WindowsDesktop.ps1 -Smoke` 编译 WPF 自检。运行生成的 `Remote.DesktopSmoke.exe out/windows/desktop-smoke`，检查布局、核对码、权限默认未选、审批只能消费一次、以及恢复后的权限文字。自检同时在环回地址启动真实主机，验证读取邀请以及停止和回收。
- 以 `Remote.DesktopSmoke.exe <隔离配置目录> <信令地址> <PEM>` 验证图形版首次上线、重启保留设备 ID、关窗驻留、托盘还原和主动退出。启用 `REMOTE_AUTO_REGISTER=1` 的信令可直接验证自动登记。旧账号路径通过进程变量 `REMOTE_DEVICE_TOKEN` 提供测试凭证。带试用地址和证书编译自检可额外复现旧 LAN 配置覆盖预设地址的升级场景。
- 使用 `python scripts/Test-LanEmulator.py --listen <Windows地址和端口> --desktop --desktop-events --stop-on-host`。脚本使用相同的本地管道连接隔离 Android 模拟器，核对实际 H.264 解码和 Windows 主动断开。另以 `--deny-session` 验证拒绝。`--signal <HTTPS地址> --signal-ca <测试证书>` 可代替 `--listen` 验证跨网邀请协议。
- Windows 10 兼容和不同 DPI 下的窗口布局、系统 Acrylic 视觉效果以及托盘交互需要分别检查。 [图形版构建](BUILD_GUIDE.md#windows-图形被控端)

## Windows 安装与升级

运行 `./scripts/Test-WindowsInstaller.ps1`。脚本使用独立的测试产品名和安装路径，在当前用户范围依次验证安装、原位升级、拒绝降级、开始菜单快捷方式和卸载。另核对可选桌面快捷方式和登录启动快捷方式指向已安装程序，并确认升级保留、卸载移除。在 Windows 安装完成页测试各勾选项，核对立即运行确实打开应用。脚本比较已安装文件的哈希，用用户配置目录中的测试标记核对数据保留，并从安装路径启动真实 Windows 环回主机。发布试用包前，另核对 MSI 和 APK 与 `SHA256SUMS.txt` 一致。

## 自动缩放首帧丢失

另测在大帧发送期间突然限速。使用同一台专用模拟器、允许 4K 的合成测试 APK 与配套大图案编码器，运行 `Test-LanEmulator.py --feedback --stamp-start --weak-trace`，分别加 `--weak-link fastedge` 和 `--weak-link wideedge`。两者初始出口 55 Mbps，依次另加 39 与 65 ms，排队上限 3900 ms。从第 16 秒起，等到一帧达到 128 KiB 后，在已发出约三分之一帧时降至 550 kbps，第 42 秒恢复。记录触发位置、之后四秒内的峰值排队和最长视频回调间隔，间隔含降速前最后一次已呈现的回调。对照第 16 至 42 秒的触摸反馈、完整按松、暂停次数与恢复原宽度的时间。没有达到大帧条件的轮次不能作为降速结果。

用隔离模拟器、合成画面、测量专用编码器与 APK，配合 `Test-LanEmulator.py --feedback --weak-trace --weak-link scale`。带宽从 15 Mbps 降至 650 kbps，出口另加 120 ms，排队最多 1200 ms。夹具在第 16 秒后丢弃第一张缩小画面的全部视频包及重发，保留缩放标记和控制消息。先核对标记的 RTP 时间戳只对应一张被丢弃的画面且没有呈现，随后检查新的呈现回执、按松匹配、画面覆盖、排队和输入暂停。另用 `cliff` 与 `deep` 避免只优化特定丢包方式。

`Test-ReceiverRecovery.js` 覆盖时间戳回绕、旧标记、新目标、增加宽度时延后补帧、已呈现取消、切换显示器取消和只请求一次。主机在没有呈现回执时仍须暂停输入，绝不能用刷新请求解除暂停。测量专用 APK 只能用于隔离设备。正式构建应通过 `Test-AndroidPayload.ps1`。

## 签名更新验收

使用隔离的 HTTPS 更新服务、同一个发布签名公钥和两个连续版本。Windows 用 `Build-WindowsDesktop.ps1 -Smoke -Version <旧版> -UpdateConfig <公开配置>` 构建自检，启动 `Remote.DesktopSmoke.exe <测试目录> --release-feed <新版>`。检查双版本显示、安装动作及 MSI 摘要、产品族和版本校验。用独立目录分别修改签名过的清单字节或原长度 MSI 的字节，切换到对应地址重新构建自检并传入 `reject-manifest` 或 `reject-package`。

在隔离 Android 模拟器安装旧 APK，运行 `python scripts/Test-ReleaseUpdateEmulator.py --current <旧版> --latest <新版>`。脚本验证后台更新提示、双版本显示、系统安装确认、覆盖后实际版本与重新检查状态。只有模拟器运行在环回 HTTPS 测试环境时，使用 adb reverse 连接主机测试端口。正式发布另验公网证书信任、旧版接入及覆盖安装保留的真实配置。 [发布步骤](BUILD_GUIDE.md#签名更新包)

### 版本界面

运行 `Remote.DesktopSmoke.exe <测试目录> --version-appearance`。自检令主窗口启用透明背景，再打开实际的「版本与更新」弹窗，核对浅色背景的渲染像素、正文颜色和当前版本。自检核对首页版本号的内容与右下角位置，并输出两张界面图。Android 在模拟器打开首页，用 `uiautomator dump` 检查右下角文字，并与 `dumpsys package org.romate.probe` 的 `versionName` 比对。更名后仍沿用原应用 ID。

### 试用更新证书续签

在隔离的 HTTPS 更新地址准备两张有效期或序列号不同但公钥相同的证书、同主机不同公钥的证书、同公钥不同主机名的证书和同公钥的过期证书。用同一份有效的签名发布目录分别运行 `remote-release serve`。用首张证书和 `config -spki-cert` 构建两端旧版客户端，随后只替换测试服务端证书。Windows 用 `--release-feed <新版>` 检查前两张证书，拒绝用例传入 `reject-tls`。Android 通过 `Test-ReleaseUpdateEmulator.py --check-only` 验证前两张证书，用 `--reject-tls` 检查其余证书。仅在环回夹具使用 adb reverse。另用旧的叶证书 SHA-256 配置验证原证书仍可用、同公钥续签后被拒绝。

### Windows 闲时自动安装

在独立信令与更新服务上使用测试产品。用相同的八位十六进制 `-TestIdentity` 给 `Build-WindowsDesktop.ps1` 和 `Build-WindowsInstaller.ps1` 构建两个版本，Windows 桌面同时预置测试信令和更新配置。旧 MSI 安装后启动，供测试源发布同一产品族的新版。测试产品的 MSI 复制为更新服务使用的 `Remote-<新版>-x64.msi` 后重新签发清单。该产品使用独立的安装路径、单实例锁和用户配置。

从隔离模拟器对测试主机发起无密码申请，保持待确认，再运行 `Test-WindowsIdleUpdate.ps1 -TestIdentity <标识> -CurrentVersion <旧版> -LatestVersion <新版> -RequirePending`。脚本通过 UI Automation 确认默认关闭，开启后检查待批准请求和旧安装仍在，拒绝请求后核对真实 MSI 升级结果、新进程及恢复在线。用连续的下一版和 `-RemainPaused -PreviouslyEnabled` 验证更新后仍保持暂停接收。Go 另覆盖本地更新命令的状态互斥，核对活跃请求不会被取消。

## 已保存设备密码连接

在独立的本机 HTTPS 信令实例启用 `-accounts-db`，设置临时 `REMOTE_SIGNUP_TOKEN`，并安装新版 Android APK。用已构建的图形主机内核运行：

```powershell
python scripts/Test-SavedDeviceEmulator.py --signal https://192.168.1.30:4852 --signal-ca out/signaling-test/server.pem
```

脚本用合成账号和设备凭证完成首次审批，重开模拟器应用而无需再次输入账号密码。验证错误设备密码被拒绝、正确密码直接取得预设键鼠权限，以及密码启用期间，无密码申请也能在 Windows 明确批准后取得控制。关闭密码权限后，确认设备恢复全量逐次审批。使用已部署的本机 TURN UDP 测试中继时可追加 `--relay-udp-port 8478`。脚本先测直连，然后仅在专用模拟器对非中继端口临时屏蔽 UDP，验证同一入口自动选择 TURN。Go 测试覆盖信令重启续期、错误签名、重放、退出撤销、密码限速、持久化和更换密码。 [构建与设置](BUILD_GUIDE.md#已保存设备密码连接)

加 `--upgrade-apk <APK路径>` 可复测覆盖安装。先在隔离模拟器安装同一工作区生成的首份 APK。脚本绑定 Windows 并登录后安装第二份 APK，验证账号与已保存设备仍可使用，再跑设备密码流程。

加 `--simplified` 验证安卓启动入口、九位 ID 查找、首次核对绑定、临时密码成功后轮换、过期的已用密码拒绝、固定密码和无密码申请。对预置同一试用信令的新版 APK 追加 `--preconfigured`。对专用公网中继追加 `--relay-udp-port 3478`，同时检查真实桌面解码后的直连与 TURN UDP。

改用 `--automatic` 可跳过账号登记，验证 Windows 首次自动上线、Android 通过设备 ID 和正确密码直接连接、临时密码轮换、无密码申请需本地核对批准、控制权限限制，以及主机重启后 ID 和已保存设备保留。APK 须预置相同信令地址和证书，信令须启用自动登记。仍可追加 `--relay-udp-port 3478` 验证自动使用 TURN。

追加 `--remembered` 验证正确固定密码产生本机授权，两端重启后点击设备即可连接。再用新固定密码启动同一 Windows 身份，核对旧授权失效、提示输入新密码、再次验证后可以直接连接。

## 设备重命名

Windows WPF 自检用临时配置验证显示名称、目录刷新、重启还原、默认名称恢复以及其他设备行和原设备 ID。Android 用预置测试信令的 APK，在隔离模拟器对上面的脚本追加 `--automatic --rename`。脚本通过临时密码连接新登记的合成 Windows 主机，从设备操作菜单改名并重启 Android，点击同一设备验证连接、解码和离开会话后的断开，再恢复默认名称并重启验证。

## 临时密码和邀请链接复制

对 WPF 自检追加 `--clipboard-sync`，使用合成设备信息实际点击复制按钮，核对邀请链接只有设备 ID、临时密码轮换后复制当前值，以及两种内容都标记为私有剪贴板数据。用预置同一测试信令的 APK 运行 `Test-SavedDeviceEmulator.py --automatic --device-link`，验证从系统打开链接、旧邀请入口粘贴、首页按链接查询以及正确密码连接后的桌面解码。

## 会话内画质

用同一版本的 Windows 主机、同目录的 NVENC 编码程序和 Android APK。在隔离模拟器运行 `Test-LanEmulator.py --adb <adb> --listen <Windows私有地址:端口> --desktop --desktop-events --expect-path direct --quality`。脚本等待 Windows 批准后播放真实桌面，在 Android 画质菜单切换三种手动档，核对编码器报告的实际档位，用解码帧计数比较流畅档和清晰档，再恢复自动模式并断开。Go 用例检查帧头、升降档阈值、节流和手动优先。

加 `--quality-loss` 可在具备 `su 0` 的隔离模拟器复现弱网测试。脚本对来自指定 Windows 私有地址的 UDP 临时施加 22% 随机丢包，核对自动降档，再移除规则并验证原会话恢复清晰档。

双端 Pion 测试从接收端发送真实 RTCP PLI，核对视频源收到请求。具备 NVIDIA 编码硬件时运行 `python scripts/Test-NvencStream.py`，验证周期关键帧到期前可主动请求同时带 SPS 和 PPS 的 IDR。请求频率上限由 Go 用例覆盖。

运行 `python scripts/Test-NvencStream.py --idle`，在同一 NVENC 流中生成变化、静止、手动固定 30 FPS 和恢复自动变化的样本，记录输出帧率、H.264 码率和静止期间的关键帧响应。Go 的 `TestDesktopIdleGapAdvancesRTPClock` 验证静止期间省略的帧不会让视频 RTP 时间戳落后，并拒绝非法间隔。用 `Test-LanEmulator.py --desktop --full-hd60` 复跑实际桌面会话和手动 60/30 FPS 切换。

用同一版本的两端运行 `Test-LanEmulator.py --desktop --full-hd60 --session-ui`，在 60 FPS 下调节画质，核对刷帧设置不变，再切至 30 FPS 并核对原画质保留。通过本机授权后切换输入模式和全屏，横竖屏切换后检查同一连接继续解码。

`--session-ui` 同时检查独立加载页、首帧后自动全屏、右侧设置面板、左上角状态信息开关和侧栏打开虚拟键盘。固定密码续用测试应使用新版 Windows 与新版 APK，该组合在完成签名应答校验后就保存授权。

追加 `Test-NvencStream.py --full-hd60` 检查 1080p60 的码流和帧节拍。运行 Go 用例 `TestNVENCFullHDWebRTC` 检查 WebRTC 环回，再用 `Test-LanEmulator.py --full-hd60` 观察真实桌面的 Android 解码帧率和切回清晰档后的变化。

### 1440p60 与 4K60

0.1.37 在 2560×1600 主屏运行 `Test-NativeDesktopQuality.py <0.1.36编码器> <新版编码器> --ffmpeg <FFmpeg>`，需要 Python 的 Tk 及 Pillow。用 `Test-NvencStream.py --qhd60` 测试原有 1440p 和 1600p 的 SPS、换档和编码节拍。隔离 Android 模拟器运行 `Test-LanEmulator.py --listen <Windows局域网地址:端口> --desktop --qhd1600`，要求实际原生尺寸及 60、30 FPS 解码切换。

运行 `python scripts/Test-NvencStream.py --qhd60 --uhd60 --independent`，解析真实 SPS 尺寸及 Level，验证独立 30/60 FPS 调节与原有 1080p120 档。设置 `REMOTE_TEST_NVENC` 后运行 `TestNVENCQuadHD60WebRTC` 和 `TestNVENCUltraHD60WebRTC`，检查双端的协商级别、到达帧率与 RTP 时间戳。`TestLarge60RequiresResolutionSpecificNegotiation` 和 `TestLargeFormat60FrameRequiresMatchingCapabilities` 验证不完整声明、超限尺寸与高刷能力冲突的拒绝。

用支持相应 H.264 解码的 Android 设备或隔离模拟器运行 `Test-LanEmulator.py --desktop --qhd60` 或 `--desktop --uhd60`，要求 60 FPS 档下持续解码，再在原会话切回 30 FPS。省略 `--desktop` 的 `--uhd60` 可用 4K 合成 Windows 测试纹理检查接收端。实体测试记录屏幕原始尺寸、可用刷新率、实际解码速度和设备类型。

### 会话内分辨率切换

运行 `python scripts/Test-NvencStream.py --resolution`，核对 4K、1080p、1440p 和返回 4K 的真实 SPS 尺寸。每次切换的首帧包含 IDR、SPS 与 PPS，所选码率档和帧率保持独立。`TestResolutionFrameRequiresNegotiatedGeometry` 拒绝越界尺寸和未协商的能力。`TestPairedPeersTransmitH264/resolution_boundary` 使用两个 WebRTC 端点验证键盘释放、等待帧回执及重新同步前拒绝输入。`TestControlledResolutionChangeRequiresPresentationChannel` 验证远程控制端没有可用的呈现回执通道时，主机释放输入并关闭会话。

Android 模拟器使用 `Test-LanEmulator.py --listen <Windows私有地址:端口> --uhd --resolution` 检查在原视频连接中解码三种尺寸。以 `--desktop --resolution --resolution-loss` 复测实际桌面，并在隔离模拟器临时施加 8% UDP 随机丢包，观察自动分辨率降低及移除规则后的恢复。测试固定画质和帧率，验证两项选择均保留。

### 会话内显示器切换

运行 Go 用例 `TestCaptureReopensOnlyWithinOriginalGeometry`，复现一次暂时性的捕获失败，检查重开原显示器及拒绝已改变坐标的显示器。真实显示模式变化中断后，观察状态提示和恢复时的输入同步。

Windows 用 `remote-nvenc-probe.exe --list-displays` 核对活动显示器的名称、物理位置和宽高。至少连接一块副屏，分别放在主屏右边和左边。通过 `Test-LanEmulator.py --listen <Windows私有地址:端口> --desktop --displays` 检查 Android 当前屏幕随选择更新、同一会话持续解码并切回主屏。用 Windows 专用测试窗口复验副屏的点击、按住鼠标时切屏及断开后释放。追加竖屏和不同 DPI 布局以检查画面与指针匹配。

没有副屏时，可构建 `go build -o out/windows/display-test/display-encoder.exe ./scripts/fixtures/display-encoder`，并将 `REMOTE_DISPLAY_FIXTURE` 指向 NVENC 测试图案输出的 `RMA1` 头、第一帧长度和第一帧 IDR 数据。以 `--encoder out/windows/display-test/display-encoder.exe --desktop --displays` 运行同一脚本。夹具模拟两块同分辨率显示器，可核对 WebView 的 RTP 呈现确认和切回流程。Go 用例验证负坐标、边缘像素和跨编码器的 RTP 时间戳。设置 `REMOTE_TEST_NVENC` 后运行 `TestWindowsDisplayPointMatchesActiveMonitor`，可以核对 Win32 实际物理坐标和显示器名称。

### 最高 120 FPS

在 NVIDIA Windows 主机运行 `python scripts/Test-NvencStream.py --high-refresh`，验证 1920×1080 H.264 Level 5.1 的实际输出帧率和会话内切回 30 FPS。设置 `REMOTE_TEST_NVENC` 为编码器的绝对路径后运行以下测试，核对接收端真实收到的 WebRTC 视频访问单元速率和 RTP 时间戳。设置 `REMOTE_TEST_NVENC_DESKTOP=1` 可在运行于高刷新率主显示器的 Windows 交互桌面上验证 DXGI 链路。

```powershell
go test -v ./apps/windows-host/lan -run '^TestNVENCHighRefreshWebRTC$' -count=1
```

Android 真机验收记录 120 FPS 档位、实际解码帧率、显示模式、动态画面呈现及持续运行的功耗和发热。60 Hz 模拟器用于回归自动与常规三档、仅观看和断开流程。

## 文本剪贴板

使用新构建的图形主机和专用 Android 模拟器。用以下命令验证批准和未批准两种会话。将地址替换为本机私有 IPv4 与端口。

```powershell
python scripts/Test-LanEmulator.py --listen 192.168.1.30:8443 --desktop --desktop-events --withhold-clipboard
python scripts/Test-LanEmulator.py --listen 192.168.1.30:8443 --desktop --desktop-events --clipboard --loss-seconds 7 --stop-on-host
python scripts/Test-LanEmulator.py --listen 192.168.1.30:8443 --desktop --desktop-events --clipboard --clipboard-sync
```

脚本只使用合成文本，通过 Android 输入框与 Windows 图形版管道验证双向收发。它检查未批准时的入口、断网时隐藏面板、恢复后重新收发，以及会话结束时关闭入口。Go 测试覆盖 UTF-8 上限、无效文本、旧轮次与通道关闭。WPF 自检追加 `--clipboard-sync` 验证 Windows 剪贴板自动收发和回传抑制，测试结束时恢复本机剪贴板。Android 的 `--clipboard-sync` 用隔离模拟器验证新复制的文本自动发送与收到文本自动写入系统剪贴板。

自动同步用例还检查新轮次默认开启且重发同一轮次事件时只通告一次。在 Android 验收时保持会话授权，可先展开通知栏再复制 Windows 测试文本，收起后确认 Android 剪贴板收到最新文本。关闭任一端的同步开关后，下一次复制应保持在本机。

## 虚拟键鼠

`Test-LanEmulator.py --listen 192.168.1.30:8443 --desktop --control --virtual-input` 通过专用 WinForms 编辑窗口实测双击后的文字输入，再从侧栏打开虚拟键鼠验证映射后的右键。`--session-ui --virtual-ui` 核对初次进入会话时系统键盘和虚拟键鼠均收起。仅使用 `--desktop --control` 时，额外验证 Android 被强制结束后释放远端鼠标。脚本只在测试窗口可见且目标坐标可达时输入。

## 触控手势

`node scripts/Test-DesktopInput.js` 验证触屏按落点点击和立即拖动、键鼠在光标处点击和相对滑动、漏抬键、手势切换、双指右键及断连释放。双指同向竖滑发送滚轮，改变间距才缩放。缩放保持中点对应的画面，限制在适应窗口的尺寸至四倍。实体鼠标和触屏均显示 Windows 原生光标。仅观看可双指缩放，会话内切换捕获画面时恢复适应窗口。模拟无中间移动的快速滑动、无效触点移动和乱序位置。Go 用例验证可靠的滑动结束坐标和丢弃上一轮包。

键鼠模式的长按边界测试验证 299 毫秒后移动只移动光标，300 毫秒后移动才按下左键。按住不动在 450 毫秒松开仍是普通点击，达到 500 毫秒再松开是右键。`Test-LanEmulator.py --desktop --control --virtual-input` 检查原生键盘、鼠标映射、两种模式的长按右键及专用测试窗口关闭按钮。先确认命中该窗口的 HTCLOSE 才发送关闭操作。

双指横移按放大后的内容边界裁剪，包含等比例适应窗口后两侧留黑的画面。回归用例放大至两倍，连续滑动至桌面右边缘和左边缘，并检查观看模式下横移和放缩都不会发送键鼠输入。

## 会话流量

运行 `node scripts/Test-ReceiverStats.js` 和 `go test ./apps/windows-host/lan -run TestSessionTraffic` 核对直连、TURN、候选变化及计数重置。用 [TURN 模拟器流程](BUILD_GUIDE.md#在模拟器验证-turn-兜底) 同一会话从直连切到中继，确认本次总量继续增加，服务器流量从 0 B 增加。结束会话并重启应用，从设置打开「流量记录」核对最后一条。`Test-WindowsController.py` 检查 Windows 控制端直连的实时显示和本地持久化。

## Windows 控制 Windows

在首页和紧凑窗口检查顶栏「控制另一台 Windows」按钮，设备列表收起时该入口仍应可见。进入控制会话后，打开「会话设置」，取消勾选「播放远端声音」并核对 WebView2 的视频元素已静音。关闭侧栏后继续验证点击和键盘输入。

把 `remote-lan-host.exe`、媒体探针和 `Build-WindowsDesktop.ps1 -Smoke` 输出放在同一目录。运行 `python scripts/Test-WindowsController.py --native <目录> --signaling <当前构建的信令程序>`。脚本启动隔离的 TLS 信令、Windows 被控端和 Windows WPF/WebView2 控制端。

先无密码申请，仅批准观看并验证真实桌面和直连状态。再用固定密码连接，从 Windows 控制窗口向专用编辑器发送点击和指定文本。关闭控制窗口后检查被控端重新上线。最后用保存的授权直接重连。测试仅向可见的专用编辑器注入测试输入。

`Test-LanEmulator.py --desktop --control --virtual-input` 通过双击唤起 Android 系统键盘并向 Windows 测试编辑框输入，验证手动打开虚拟键鼠，以及触屏和相对触控板模式的长按只发右键。只加 `--desktop --control` 可检查从侧栏主动打开键盘，以及 Android 进程结束后的按键释放。

在 Android 模拟器向专用 Windows 编辑窗口双指轻点，核对收到一次右键。再以编辑窗口中点为缩放中心，改变两指距离到两倍及原距离，分别点击同一目标在放大和还原后的显示位置，核对 Windows 指针落在同一物理像素附近。0.1.11 最终 APK 在 API 35 模拟器用 Android 系统触摸事件通过上述检查。

## 外接鼠标与远端光标

0.1.41 的播放延迟回归使用 `go test ./apps/windows-host/lan -run TestPairedPeersTransmitH264` 检查真实 RTP 包中协商的扩展 ID、切换后的播放范围与 H.264 负载。用 `node scripts/Test-ReceiverRecovery.js` 检查直连、开启声音、丢包、TURN、TCP 和数据不足时的选择。对比两版 MSI 中的编码器，并用 `Test-NvencTextQuality.py --motion` 比较 1080p、4K 运动文字样本。为隔离自动分辨率切换的影响，可在 `--mouse-latency` 后加 `--fixed-video`，固定清晰档、30 FPS 和最高分辨率。

在隔离 API 35 模拟器和交互式 Windows 测试桌面运行 `python scripts/Test-LanEmulator.py --listen <Windows局域网地址:端口> --desktop --mouse-latency`。脚本授权本次控制，以合成窗口的颜色标记区分 Windows 光标响应和 Android 视频反馈，输出中位数和 P95。测试期间保持鼠标空闲。用 `node scripts/Test-DesktopInput.js` 检查首个位置立即发送、连续移动合并、通道排空补发和点击后取消旧位置。

在交互测试桌面用 `scripts/Test-LanEmulator.py --listen <Windows局域网地址:端口> --desktop --control --primary-clicks` 检查蓝牙鼠标左键和触屏轻点。脚本在临时全屏测试窗口记录按下、抬起，再由独立输入源留下左键按下状态，分别要求同一会话的两种点击均产生完整的一对事件，并在释放后恢复未按下。去掉 `--control` 后，测试窗口应收不到两种点击。

0.1.36 在主显示器上运行 `Test-EncodedCursor.py --encoder <编码器> --ffmpeg <FFmpeg>`。该用例移动真实 Windows 系统箭头，检查静止测试窗口的 H.264 解码像素，两次采样应分别仅在当前位置出现光标。附加 `--software` 可验证 Media Foundation 路径，`--text-cursor` 可检查浅色背景上的文本指针。Windows 在 150% 缩放的桌面执行 `go test ./apps/windows-host/lan -run TestPhysicalCursorUsesMonitorPixels -count=1 -v`，应读到物理像素坐标。API 35 隔离模拟器的 `Test-LanEmulator.py --desktop --mouse-hover` 用蓝牙总线虚拟鼠标的相对移动报告验证仅观看，追加 `--control` 验证无按键悬停控制及原有输入释放流程。

`go test ./apps/windows-host/lan -run TestWindowsCursorShape` 检查 Windows 系统箭头和文本指针的不同位图及热点。Node 用例检查实际形状数据、反色掩码、畸形数据边界、实体鼠标下的远端位置与 Windows 隐藏光标。模拟器用蓝牙总线输入设备和临时配对式弹窗覆盖打开的桌面，回到应用后确认原会话继续解码且键鼠可用。真机验收需覆盖实际蓝牙配对界面和各厂商指针渲染。

用 `node scripts/Test-DesktopInput.js` 在活动手势和抬手后发送最新的 Windows 位置，核对位置立即可见、乱序帧不替换较新位置、缺少原生位图时没有光标。新版帧在相邻轮次重复旧位置时不能确认输入起点，当前轮次回传的实际落点用于下一次相对触控。外接鼠标点击后切换触屏的用例核对早前采样不会覆盖新起点。手势用例核对适应窗口和已放大画面的双指水平平移、返回和仅观看限制。

运行 `go test ./apps/windows-host/lan -run TestCursorPayload` 和 `node scripts/Test-DesktopInput.js`，检查共享屏坐标、仅观看显示、乱序丢弃和断开清理。在已授权控制的模拟器会话中，使用 `adb shell input mouse scroll 145 300` 注入鼠标来源而没有滚动轴变化的事件。展开会话设置，确认显示「控制模式 · 键鼠」。选择仅观看后再次发送鼠标事件，验证仍保持仅观看。真机复验同时检查蓝牙或 USB 鼠标、整屏缩放和显示器切换。

## Windows 本机卡片

将窗口缩到能截断本机信息的尺寸，在卡片内向下滚动，可完整看到键鼠控制状态及开关。桌面自检模拟紧凑布局和滚轮事件，核对细指示条和较宽的拖动区域，输出常规与紧凑主页的渲染图。新配置、缺少键鼠控制字段的旧配置均默认开启，显式关闭后保留仅观看选择。

## 连接诊断

```powershell
node scripts/Test-ReceiverStats.js
node scripts/Test-DesktopInput.js
node scripts/Test-ReceiverRecovery.js
python scripts/Test-LanEmulator.py --listen 192.168.1.30:8443 --desktop --diagnostics --expect-path direct --loss-seconds 7
$smoke = ./scripts/Build-WindowsDesktop.ps1 -Smoke
& $smoke out/windows/diagnostics-smoke
```

将监听地址替换为本机的 LAN 地址。Android 会话侧栏的「连接诊断」显示实际路径、网络 RTT、抖动、最近采样视频丢包、视频和音频接收码率、解码时长、缓冲及可用的帧率和卡顿指标。取不到的指标不显示。RTT 表示网络往返时间。Node 测试覆盖计数重置、跨路径和恢复后取样、单位转换和地址脱敏，指标定义参照 WebRTC Stats。 [W3C WebRTC Stats](https://www.w3.org/TR/webrtc-stats/)

在双端控制界面确认「应答至首帧回调」在同次会话切路后保持，首次呈现前已中断则不估算。检查 30 秒内的点击至光标回报 P50/P95、匹配数和「不含画面」提示。重复回报、旧轮次、仅键盘事件不应增加样本。一次仅等待最新位置操作，超过 10 秒的回报丢弃，每次暂停清除。诊断报告不得含有光标位置、输入内容或网络地址。

API 35 模拟器在真 Windows 桌面会话暂停 UDP 7 秒后恢复，并核对实时路径、实际码率、断线恢复事件、重启后的最近报告、主动复制及清除。Windows WPF 自检向正常状态处理入口注入授权、恢复和错误事件，检查设置弹窗、持久化、脱敏和清除，并验证后端环回启动停止。

## 文件传输

使用专用 Android 模拟器和新构建的图形主机。将地址换为本机私有 IPv4 和端口。

```powershell
python scripts/Test-LanEmulator.py --listen 192.168.1.30:8443 --desktop --desktop-events --files
python scripts/Test-LanEmulator.py --listen 192.168.1.30:8443 --desktop --desktop-events --withhold-files
```

脚本使用合成二进制文件，两端分别保存并验证 SHA-256。Android 测试走系统选取和保存位置的流程。Windows 测试通过图形主机的私有管道提供本地测试路径。Go WebRTC 测试校验顺序、长度、哈希、目标路径竞态和断网清理。WPF 自检验证默认不批准及可见的接收请求。

## Windows 系统声音

Android 侧栏顶部应显示本次声音动作。Windows 共享并自动转播时显示「关闭声音」，关闭后可点「开启声音」。未获授权时显示禁用的「远端声音不可用」。用下列转播场景和 `--withhold-audio` 分别复测。

- 在隔离 Android 模拟器使用 `--desktop --desktop-events --audio-capture <音频采集程序> --routed-audio`，批准键鼠和系统声音。检查进入会话后自动播放、Windows 默认播放设备静音、Android 解码出非静音测试音，关闭后 Windows 恢复原静音状态。
- 在隔离 Android 模拟器用 `--desktop --audio-capture <音频采集程序>` 验证实际桌面与系统声音。Windows 批准 `allow-audio` 后，脚本先确认采集进程尚未启动，再播放短时合成音，打开 Android 声音，检查实际正在播放的解码音轨出现非静音能量。随后静音，等候 Windows 停发回执并检查该进程已经退出。再开启声音后重复检测。与旧端点混用时，`--legacy-audio` 验证原有的接收端静音。
- 另用 `--withhold-audio` 保留可用采集程序并选择 `allow`，核对仍能播放桌面画面且 Android 未提供声音开关。Go 测试验证审批命令、音频 SDP 和管道帧边界。
- 关闭首页的自动播放设置，用同一命令追加 `--manual-route` 检查手动开启。交互测试桌面可运行 `python scripts/Test-AudioRouteGuard.py <音频采集程序>`，脚本短暂切换默认端点静音，分别验证初始开声与静音状态下正常停止和主机异常退出后的恢复，并还原测试前状态。
- 分别测量真机扬声器、默认输出设备切换、长时间音画同步和端到端时延。 [构建和运行](BUILD_GUIDE.md#windows-系统声音)


## 4K120、弱网与首帧冻结

- 用 `scripts/Test-NvencStream.py --uhd120` 和 `--uhd120 --software` 分别验证参数集、帧尺寸与实际编码速度。Go 的 `TestNVENCUltraHD120WebRTC` 通过 RTP 收包计数与时间戳测量传输帧率。
- 将隔离构建的 `remote-stream-fixture.exe` 放入测试主机目录并命名为 `remote-nvenc-probe.exe`。用 `Test-WindowsController.py --uhd120 --freeze-after-first` 测试授权观看、第一帧之后停止输出、原会话继续解码及 4K 实际帧率。此夹具仅用于测试。
- Android 可用隔离模拟器限速并增加延迟后验证首帧，使用 `Test-LanEmulator.py --resolution --resolution-loss` 验证切档、持续解码及撤销丢包后的恢复。
- 低带宽直连起播回归在隔离模拟器为测试主机的入站 UDP 配置每秒 65 包、突发 16 包的限流规则。添加 `--watch-frames 6`，核对配对、首帧和六轮解码进展。每轮先等待八秒，再等候界面轮询，不允许把轮询间隔当作实际帧率。保存放行与丢弃计数并删除测试规则。省略轮数时检查一轮。

## 手机屏幕共享验收

只可在自建的空白 RemoteLanApi35 和 RemoteViewerApi35 运行以下测试。两台都应关闭快照，以免保存投影令牌或邀请。默认 ADB 端口分别为 5586 和 5590。使用临时私网证书、专用测试包和只接受本机地址的测试中继。禁止将调试包当作正式包发布。真实手机的系统授权由用户操作。

1. 使用固定 Android NDK，`./scripts/Build-ShareFixture.ps1 -Directory ./out/share-check -Address <私网地址> -Port <空闲端口>`。脚本仅在输出副本中启用不同的测试包名、私有文件读写和 debug 标记。正式 Android 源码不读取测试邀请。
2. `python scripts/Test-AndroidSharing.py --directory ./out/share-check --signaling <信令测试程序> --ffmpeg <ffmpeg>` 验证拒绝、取消、手机停止、观看端停止、息屏。Pion 测试端通过标准输入接收邀请，测试程序比较核对码，解码到空输出。五组结束后都要求 MediaProjection 为空。
3. 增加 `--modes webview --relay <turn-relay测试程序>` 使用第二台 Android。核对可见的只读状态和帧数递增、工具栏不显示桌面控制、断开后系统停止投影。另用新目录构建 `-RelayOnly` 测试副本，分别传 `--transport udp` 和 `--transport tcp`，要求实际选中的线路相符。
4. Windows 使用 `Build-WindowsDesktop.ps1 -Smoke` 和同目录的测试主机，增加 `--modes windows --native <测试主机目录> --relay <turn-relay测试程序>`，核对仅接收一个视频流、无新桌面绑定、无剪贴板与控制权限。可加 `--rotate` 检验同一授权内竖屏切横屏并恢复原设置。可加 `--stun-only` 单测反射候选。测试结束移除独立共享测试包。
5. 正式包回读后检查包名、签名和版本，四个 ABI 分别包含 `libremote_share.so`，含依赖说明，无调试开关、测试包名和私有邀请文件读写。手机端的入口只在打入本机共享库的构建中显示。
6. 使用第 3、4 项的同一夹具，运行 `--modes webview-pointer`、`--modes windows-pointer`。观看端在授权前无标注入口。手机端批准后向画面中心发一个指点，核对系统仅短暂出现一个不可交互红圈，自动清除后由手机撤销。撤销后入口消失，观看和停止仍有效。禁止为通过测试而给用户手机授予悬浮权限。用 `go test ./apps/android-controller/share -run 'TestPhonePointer|TestSharePeer'` 检查过期心跳、撤销、会话关闭和 TURN 无应答。

## 持续操作

`Test-LanEmulator.py --weak-link wifi --weak-seconds 600 --feedback --weak-trace` 使用带时间戳的隔离收发端。超过 150 秒时在同一台专用模拟器仅持续收集测试接收进程的数字帧标记，防止系统日志环覆盖起始数据。得到按松计数、非预期暂停、真实呈现时间戳、可匹配画面和分位数后，再核对主动断开。排队统计仍单列第 16 至 42 秒，长时结果明确时间段。
