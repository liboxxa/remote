package org.romate.probe;

import android.content.Context;
import java.io.File;
import java.nio.ByteBuffer;

// Loaded only by the separate projection process after system authorization.
final class ShareTransport {
    static final int KEYFRAME = 1 << 16;
    static final int MAX_FRAME = 512 << 10;

    static boolean available(Context context) {
        return new File(context.getApplicationInfo().nativeLibraryDir, "libromate_share.so").isFile();
    }

    static long open(boolean playback) {
        System.loadLibrary("romate_share");
        return create(playback);
    }

    private static native long create(boolean playback);
    static native boolean setPointer(long id, boolean enabled);
    static native long takePointer(long id);
    static native int audioRequest(long id);
    static native void audioError(long id, int request);
    static native void revokeAudio(long id);
    static native boolean audio(long id, int request, ByteBuffer data, int offset, int length, long ptsMicros);
    static native byte[] answer(long id, byte[] servers, byte[] offer);
    static native int state(long id);
    static native boolean frame(long id, ByteBuffer data, int offset, int length, long ptsMicros);
    static native void close(long id);
}
