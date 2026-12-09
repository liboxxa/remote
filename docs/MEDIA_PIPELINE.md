# 媒体链路

计划从 DXGI 获取 D3D11 桌面纹理，经 GPU 颜色转换到 NV12，交由 Media Foundation H.264 编码，再通过 WebRTC 发送。Android MediaCodec 优先选硬件组件并输出到 Surface。通过时间戳和队列长度定位各阶段延迟。后续评估静态画面降帧、脏区、GPU 零拷贝、动态分辨率、HEVC 和 AV1。音频计划采用 WASAPI Loopback 和 Opus，可独立关闭。

锁屏、显示模式变化、设备丢失、旋转及 DPI 均进入真实设备测试。 [DXGI](https://learn.microsoft.com/en-us/windows/win32/direct3ddxgi/desktop-dup-api) · [MediaCodec](https://developer.android.com/reference/android/media/MediaCodec)
