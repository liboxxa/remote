// Only application-owned buffers cross JNI. No Java object is retained.
#include <jni.h>
#include <stdlib.h>
#include "_cgo_export.h"

#define ROMATE(name) Java_org_romate_probe_ShareTransport_##name

JNIEXPORT jlong JNICALL ROMATE(create)(JNIEnv* env, jclass type, jboolean playback) {
    return romateShareNew(playback == JNI_TRUE);
}

JNIEXPORT jint JNICALL ROMATE(audioRequest)(JNIEnv* env, jclass type, jlong id) {
    return romateAudioRequest(id);
}

JNIEXPORT jboolean JNICALL ROMATE(setPointer)(JNIEnv* env, jclass type, jlong id, jboolean enabled) {
    return romateSetPointer(id, enabled == JNI_TRUE) == 1;
}

JNIEXPORT jlong JNICALL ROMATE(takePointer)(JNIEnv* env, jclass type, jlong id) {
    return romateTakePointer(id);
}

JNIEXPORT void JNICALL ROMATE(audioError)(JNIEnv* env, jclass type, jlong id, jint request) {
    if (request > 0) romateAudioError(id, request);
}

JNIEXPORT void JNICALL ROMATE(revokeAudio)(JNIEnv* env, jclass type, jlong id) {
    romateRevokeAudio(id);
}

JNIEXPORT jboolean JNICALL ROMATE(audio)(JNIEnv* env, jclass type, jlong id, jint request, jobject src,
                                         jint offset, jint n, jlong pts) {
    if (!src || request <= 0 || offset < 0 || n < 1 || n > 1140 || pts < 0) return JNI_FALSE;
    if ((*env)->GetDirectBufferCapacity(env, src) < (jlong)offset + n) return JNI_FALSE;
    jbyte* p = (*env)->GetDirectBufferAddress(env, src);
    return p && romateShareAudio(id, request, p+offset, n, pts) ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT void JNICALL ROMATE(close)(JNIEnv* env, jclass type, jlong id) {
    romateShareClose(id);
}

JNIEXPORT jint JNICALL ROMATE(state)(JNIEnv* env, jclass type, jlong id) {
    return romateShareState(id);
}

JNIEXPORT jbyteArray JNICALL ROMATE(answer)(JNIEnv* env, jclass type, jlong id,
                                            jbyteArray servers, jbyteArray offer) {
    if (!servers || !offer) return NULL;
    const jsize n = (*env)->GetArrayLength(env, servers);
    const jsize k = (*env)->GetArrayLength(env, offer);
    if (n < 2 || n > 8192 || k < 1 || k > 49152) return NULL;
    jbyte *buf = malloc(n + k + 49152);
    if (!buf) return NULL;
    jbyteArray out = NULL;
    (*env)->GetByteArrayRegion(env, servers, 0, n, buf);
    if ((*env)->ExceptionCheck(env)) goto done;
    (*env)->GetByteArrayRegion(env, offer, 0, k, buf+n);
    if ((*env)->ExceptionCheck(env)) goto done;
    const jint length = romateShareAnswer(id, buf, n, buf+n, k, buf+n+k);
    if (length > 0 && length <= 49152) {
        out = (*env)->NewByteArray(env, length);
        if (out) (*env)->SetByteArrayRegion(env, out, 0, length, buf+n+k);
    }
done:
    free(buf);
    return out;
}

JNIEXPORT jboolean JNICALL ROMATE(frame)(JNIEnv* env, jclass type, jlong id, jobject src,
                                          jint offset, jint n, jlong pts) {
    if (!src || offset < 0 || n < 1 || n > 524288 || pts < 0) return JNI_FALSE;
    if ((*env)->GetDirectBufferCapacity(env, src) < (jlong)offset + n) return JNI_FALSE;
    jbyte* p = (*env)->GetDirectBufferAddress(env, src);
    return p && romateShareFrame(id, p+offset, n, pts) ? JNI_TRUE : JNI_FALSE;
}
