package org.romate.probe;

import android.media.AudioAttributes;
import android.media.AudioFormat;
import android.media.AudioPlaybackCaptureConfiguration;
import android.media.AudioRecord;
import android.media.MediaCodec;
import android.media.MediaFormat;
import android.media.projection.MediaProjection;
import android.os.SystemClock;

import java.io.IOException;
import java.nio.ByteOrder;

// One session, one local approval, one viewer unmute. The only input is
// Android's projection-scoped playback mix. Never fall back to a microphone.
final class ShareAudio implements Runnable {
    private static final int RATE = 48000, SAMPLES = RATE / 50;
    private final MediaProjection projection;
    private final long handle;
    final int request;
    private volatile boolean closed;
    volatile boolean finished;

    ShareAudio(MediaProjection projection, long handle, int request) {
        this.projection = projection;
        this.handle = handle;
        this.request = request;
    }

    void start() { new Thread(this, "share-playback").start(); }
    void close() { closed = true; }

    private boolean enabled() {
        return !closed && ShareTransport.audioRequest(handle) == request;
    }

    @Override public void run() {
        AudioRecord record = null;
        MediaCodec codec = null;
        try {
            if (!enabled()) return;
            var mix = new AudioPlaybackCaptureConfiguration.Builder(projection)
                    .addMatchingUsage(AudioAttributes.USAGE_MEDIA)
                    .addMatchingUsage(AudioAttributes.USAGE_GAME).build();
            int encoding = AudioFormat.ENCODING_PCM_16BIT;
            int minimum = AudioRecord.getMinBufferSize(RATE, AudioFormat.CHANNEL_IN_MONO, encoding);
            if (minimum <= 0) throw new IllegalStateException();
            var source = new AudioFormat.Builder().setEncoding(encoding).setSampleRate(RATE)
                    .setChannelMask(AudioFormat.CHANNEL_IN_MONO).build();
            record = new AudioRecord.Builder().setAudioPlaybackCaptureConfig(mix).setAudioFormat(source)
                    .setBufferSizeInBytes(Math.max(minimum, 4 * SAMPLES * 2)).build();
            if (record.getState() != AudioRecord.STATE_INITIALIZED) throw new IllegalStateException();
            var format = MediaFormat.createAudioFormat(MediaFormat.MIMETYPE_AUDIO_OPUS, RATE, 1);
            format.setInteger(MediaFormat.KEY_BIT_RATE, 32000);
            format.setInteger(MediaFormat.KEY_MAX_INPUT_SIZE, SAMPLES * 2);
            codec = MediaCodec.createEncoderByType(MediaFormat.MIMETYPE_AUDIO_OPUS);
            codec.configure(format, null, null, MediaCodec.CONFIGURE_FLAG_ENCODE);
            if (!enabled()) return;
            codec.start();
            record.startRecording();
            if (record.getRecordingState() != AudioRecord.RECORDSTATE_RECORDING) throw new IllegalStateException();
            encode(record, codec);
        } catch (IOException | RuntimeException e) {
            if (!closed) ShareTransport.audioError(handle, request);
        } finally {
            if (record != null) {
                try { record.release(); } catch (RuntimeException ignored) { }
            }
            if (codec != null) {
                try { codec.release(); } catch (RuntimeException ignored) { }
            }
            finished = true;
        }
    }

    // Nonblocking reads keep dismissal responsive. One 20 ms PCM block
    // and the platform's bounded codec buffers are all we keep in memory.
    private void encode(AudioRecord record, MediaCodec codec) {
        var info = new MediaCodec.BufferInfo();
        short[] pcm = new short[SAMPLES];
        int offset = 0;
        long next = 0, lastOutput = SystemClock.elapsedRealtime();
        while (enabled()) {
            if (offset < SAMPLES) {
                int n = record.read(pcm, offset, SAMPLES - offset, AudioRecord.READ_NON_BLOCKING);
                if (n < 0) throw new IllegalStateException();
                offset += n;
            }
            if (offset == SAMPLES) {
                int input = codec.dequeueInputBuffer(0);
                if (input >= 0) {
                    var buffer = codec.getInputBuffer(input);
                    if (buffer == null || buffer.capacity() < SAMPLES * 2) throw new IllegalStateException();
                    buffer.clear().order(ByteOrder.nativeOrder()).asShortBuffer().put(pcm);
                    long now = SystemClock.elapsedRealtimeNanos() / 1000;
                    if (next == 0 || now - next > 120000) next = now;
                    codec.queueInputBuffer(input, 0, SAMPLES * 2, next, 0);
                    next += 20000;
                    offset = 0;
                }
            }
            int output = codec.dequeueOutputBuffer(info, 0);
            if (output >= 0) {
                try {
                    if (info.size <= 0 || (info.flags & MediaCodec.BUFFER_FLAG_CODEC_CONFIG) != 0) continue;
                    if (!enabled()) return;
                    var packet = codec.getOutputBuffer(output);
                    if (packet == null || info.size > 1140 || info.size > packet.remaining() ||
                            !ShareTransport.audio(handle, request, packet, packet.position(), info.size, info.presentationTimeUs)) {
                        if (enabled()) throw new IllegalStateException();
                        return;
                    }
                    lastOutput = SystemClock.elapsedRealtime();
                } finally { codec.releaseOutputBuffer(output, false); }
            } else {
                if (SystemClock.elapsedRealtime() - lastOutput > 3500) throw new IllegalStateException();
                SystemClock.sleep(4);
            }
        }
    }
}
