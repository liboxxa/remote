package org.remote.probe;

import android.content.Context;
import android.media.MediaCodec;
import android.media.MediaCodecInfo;
import android.media.MediaCodecList;
import android.media.MediaExtractor;
import android.media.MediaFormat;
import android.net.Uri;
import android.view.Surface;

import java.io.IOException;
import java.util.concurrent.TimeUnit;

final class HardwareDecoder {
    private static final String AVC = MediaFormat.MIMETYPE_VIDEO_AVC;
    private static final long MAX_CLIP_US = 15_000_000;
    private static final long IO_TIMEOUT_US = 10_000;

    private HardwareDecoder() {}

    static String play(Context context, Uri uri, Surface output, boolean allowSoftware)
            throws IOException, InterruptedException {
        var extractor = new MediaExtractor();
        try {
            extractor.setDataSource(context, uri, null);
            var format = selectVideo(extractor);
            var info = chooseDecoder(format, allowSoftware);
            var capabilities = info.getCapabilitiesForType(AVC);
            if (capabilities.isFeatureSupported(MediaCodecInfo.CodecCapabilities.FEATURE_LowLatency)) {
                format.setInteger(MediaFormat.KEY_LOW_LATENCY, 1);
            }
            String backend = info.isHardwareAccelerated() ? "硬解" : "软解";
            int frames = decode(extractor, format, info.getName(), output);
            return backend + " · " + info.getName() + " · 已向 Surface 提交 " + frames + " 帧";
        } finally {
            extractor.release();
        }
    }

    private static MediaCodecInfo chooseDecoder(MediaFormat format, boolean allowSoftware)
            throws IOException {
        MediaCodecInfo software = null;
        for (var info : new MediaCodecList(MediaCodecList.REGULAR_CODECS).getCodecInfos()) {
            if (info.isEncoder()) {
                continue;
            }
            for (var type : info.getSupportedTypes()) {
                if (AVC.equalsIgnoreCase(type) && info.getCapabilitiesForType(type).isFormatSupported(format)) {
                    if (info.isHardwareAccelerated()) {
                        return info;
                    }
                    if (allowSoftware && software == null && info.isSoftwareOnly()) {
                        software = info;
                    }
                }
            }
        }
        if (software != null) {
            return software;
        }
        throw new IOException(allowSoftware ? "没有支持该文件的 H.264 解码器"
                : "没有支持该文件的 H.264 硬件解码器");
    }

    private static MediaFormat selectVideo(MediaExtractor extractor) throws IOException {
        for (int index = 0; index < extractor.getTrackCount(); index++) {
            var format = extractor.getTrackFormat(index);
            if (!AVC.equals(format.getString(MediaFormat.KEY_MIME))) {
                continue;
            }
            int width = format.getInteger(MediaFormat.KEY_WIDTH);
            int height = format.getInteger(MediaFormat.KEY_HEIGHT);
            long duration = format.getLong(MediaFormat.KEY_DURATION, -1);
            if (width < 1 || height < 1 || width > 1920 || height > 1080
                    || duration < 1 || duration > MAX_CLIP_US) {
                throw new IOException("请选择 1920×1080 以内、时长不超过 15 秒的 H.264 文件");
            }
            extractor.selectTrack(index);
            return format;
        }
        throw new IOException("文件中没有 H.264 视频轨");
    }

    private static int decode(MediaExtractor extractor, MediaFormat format, String name,
            Surface surface) throws IOException, InterruptedException {
        var codec = MediaCodec.createByCodecName(name);
        try {
            codec.configure(format, surface, null, 0);
            codec.start();
            var info = new MediaCodec.BufferInfo();
            boolean inputEnded = false;
            int frames = 0;
            long firstPtsUs = Long.MIN_VALUE;
            long playbackStart = 0;
            long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(25);

            while (System.nanoTime() < deadline) {
                if (Thread.currentThread().isInterrupted() || !surface.isValid()) {
                    throw new InterruptedException();
                }
                if (!inputEnded) {
                    inputEnded = queueSample(extractor, codec);
                }
                int outputIndex = codec.dequeueOutputBuffer(info, IO_TIMEOUT_US);
                if (outputIndex < 0) {
                    continue;
                }
                boolean ended = (info.flags & MediaCodec.BUFFER_FLAG_END_OF_STREAM) != 0;
                if (info.size > 0) {
                    if (firstPtsUs == Long.MIN_VALUE) {
                        firstPtsUs = info.presentationTimeUs;
                        playbackStart = System.nanoTime();
                    }
                    long elapsedUs = info.presentationTimeUs - firstPtsUs;
                    if (elapsedUs < 0 || elapsedUs > MAX_CLIP_US) {
                        throw new IOException("解码时间戳超出验证范围");
                    }
                    long delayNs = playbackStart + TimeUnit.MICROSECONDS.toNanos(elapsedUs)
                            - System.nanoTime();
                    if (delayNs > 0) {
                        TimeUnit.NANOSECONDS.sleep(delayNs);
                    }
                    codec.releaseOutputBuffer(outputIndex, true);
                    frames++;
                } else {
                    codec.releaseOutputBuffer(outputIndex, false);
                }
                if (ended) {
                    if (frames == 0) {
                        throw new IOException("解码器未输出画面");
                    }
                    return frames;
                }
            }
            throw new IOException("解码未在 25 秒内结束");
        } finally {
            codec.release();
        }
    }

    private static boolean queueSample(MediaExtractor extractor, MediaCodec codec) throws IOException {
        int index = codec.dequeueInputBuffer(IO_TIMEOUT_US);
        if (index < 0) {
            return false;
        }
        var buffer = codec.getInputBuffer(index);
        if (buffer == null) {
            throw new IOException("解码器输入缓冲不可用");
        }
        long sampleSize = extractor.getSampleSize();
        if (sampleSize < 0) {
            codec.queueInputBuffer(index, 0, 0, 0, MediaCodec.BUFFER_FLAG_END_OF_STREAM);
            return true;
        }
        if (sampleSize > buffer.capacity()) {
            throw new IOException("视频帧超出解码器输入缓冲");
        }
        buffer.clear();
        int length = extractor.readSampleData(buffer, 0);
        if (length != sampleSize || extractor.getSampleTime() < 0) {
            throw new IOException("视频样本不完整");
        }
        codec.queueInputBuffer(index, 0, length, extractor.getSampleTime(), 0);
        extractor.advance();
        return false;
    }
}
