// Only application-owned buffers cross JNI. No Java object is retained.
#include <jni.h>
#include <stdlib.h>
#include "_cgo_export.h"

#define REMOTE(name) Java_org_remote_probe_ShareTransport_##name

JNIEXPORT jlong JNICALL REMOTE(create)(JNIEnv* env, jclass type, jboolean playback) {
    return remoteShareNew(playback == JNI_TRUE);
}

JNIEXPORT jint JNICALL REMOTE(audioRequest)(JNIEnv* env, jclass type, jlong id) {
    return remoteAudioRequest(id);
}

JNIEXPORT jboolean JNICALL REMOTE(setPointer)(JNIEnv* env, jclass type, jlong id, jboolean enabled) {
    return remoteSetPointer(id, enabled == JNI_TRUE) == 1;
}

JNIEXPORT jlong JNICALL REMOTE(takePointer)(JNIEnv* env, jclass type, jlong id) {
    return remoteTakePointer(id);
}

JNIEXPORT void JNICALL REMOTE(audioError)(JNIEnv* env, jclass type, jlong id, jint request) {
    if (request > 0) remoteAudioError(id, request);
}

JNIEXPORT void JNICALL REMOTE(revokeAudio)(JNIEnv* env, jclass type, jlong id) {
    remoteRevokeAudio(id);
}

JNIEXPORT jboolean JNICALL REMOTE(audio)(JNIEnv* env, jclass type, jlong id, jint request, jobject src,
                                         jint offset, jint n, jlong pts) {
    if (!src || request <= 0 || offset < 0 || n < 1 || n > 1140 || pts < 0) return JNI_FALSE;
    if ((*env)->GetDirectBufferCapacity(env, src) < (jlong)offset + n) return JNI_FALSE;
    jbyte* p = (*env)->GetDirectBufferAddress(env, src);
    return p && remoteShareAudio(id, request, p+offset, n, pts) ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT void JNICALL REMOTE(close)(JNIEnv* env, jclass type, jlong id) {
    remoteShareClose(id);
}

JNIEXPORT jint JNICALL REMOTE(state)(JNIEnv* env, jclass type, jlong id) {
    return remoteShareState(id);
}

JNIEXPORT jbyteArray JNICALL REMOTE(answer)(JNIEnv* env, jclass type, jlong id,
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
    const jint length = remoteShareAnswer(id, buf, n, buf+n, k, buf+n+k);
    if (length > 0 && length <= 49152) {
        out = (*env)->NewByteArray(env, length);
        if (out) (*env)->SetByteArrayRegion(env, out, 0, length, buf+n+k);
    }
done:
    free(buf);
    return out;
}

JNIEXPORT jboolean JNICALL REMOTE(frame)(JNIEnv* env, jclass type, jlong id, jobject src,
                                          jint offset, jint n, jlong pts) {
    if (!src || offset < 0 || n < 1 || n > 524288 || pts < 0) return JNI_FALSE;
    if ((*env)->GetDirectBufferCapacity(env, src) < (jlong)offset + n) return JNI_FALSE;
    jbyte* p = (*env)->GetDirectBufferAddress(env, src);
    return p && remoteShareFrame(id, p+offset, n, pts) ? JNI_TRUE : JNI_FALSE;
}
