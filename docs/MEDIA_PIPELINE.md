# 媒体链路

计划从 DXGI 获取 D3D11 桌面纹理，经 GPU 颜色转换到 NV12，交由 Media Foundation H.264 编码，再通过 WebRTC 发送。Android MediaCodec 优先选硬件组件并输出到 Surface。通过时间戳和队列长度定位各阶段延迟。后续评估静态画面降帧、脏区、GPU 零拷贝、动态分辨率、HEVC 和 AV1。

锁屏、显示模式变化、设备丢失、旋转及 DPI 均进入真实设备测试。 [DXGI](https://learn.microsoft.com/en-us/windows/win32/direct3ddxgi/desktop-dup-api) · [MediaCodec](https://developer.android.com/reference/android/media/MediaCodec)


Windows 探针已验证 DXGI 桌面纹理通过一次 D3D11 GPU 内复制进入 NVENC H.264。它复用一个输入和一个输出缓冲，用同步方式取回码流。后续产品路径按硬件性能和延迟测量选择颜色转换、缓冲深度和编码策略。 [实测](PERFORMANCE.md)

## 局域网实时路径

Windows 使用 DXGI 获得主显示器纹理。D3D11 将较大画面在 GPU 上缩放至 1280×720 以内，每秒最多编码 30 帧。NVENC 采用 H.264 Constrained Baseline Level 3.1、CBR 4 Mbps 和周期性 IDR。Windows 的 Pion 进程通过本地管道逐帧读取 Annex B，封装为加密 WebRTC 视频。Android WebView 接收视频并报告真实解码帧数及尺寸。静态桌面使用最近纹理，动态档位、PLI 响应及零复制封装仍待实现。

## Windows 系统音频

Windows 为每次会话单独批准系统音频。两端支持按需控制时，Android 开启声音后，独立采集进程通过 WASAPI Loopback 读取默认播放端点，转换为 48 kHz 双声道。PCM 队列最多缓存三个 20 毫秒帧，libopus 以 96 kbps 为目标码率输出 20 毫秒包。Pion 将 Opus 和 H.264 通过同一个 WebRTC 会话发送。采集进程停止时仍可继续观看视频。 [WASAPI 环回采集](https://learn.microsoft.com/en-us/windows/win32/coreaudio/loopback-recording) · [Opus RTP 封装](https://www.rfc-editor.org/rfc/rfc7587.html)

Android 收到审批后的音频能力后显示「开启声音」。静音会立即关闭 Android 播放，同时请求 Windows 停止采集和发送。Windows 发回采集结束回执，断开会话时也会回收采集进程。 [声音控制协议](PROTOCOL.md#系统音频控制) · [音频验收步骤](TEST_PLAN.md#windows-系统声音)
