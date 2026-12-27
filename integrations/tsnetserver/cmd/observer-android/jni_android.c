//go:build android && observer_full && cgo

#include <jni.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include "_cgo_export.h"

static JavaVM *runtimeVM;
static jclass bridge;
static jmethodID protectID, treeID, fileID;

JNIEXPORT jint JNICALL JNI_OnLoad(JavaVM *vm, void *unused) {
    JNIEnv *env = NULL;
    if ((*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6) != JNI_OK) return JNI_ERR;
    jclass cls = (*env)->FindClass(env, "org/tailnetobserver/full/Bridge");
    if (!cls) return JNI_ERR;
    bridge = (*env)->NewGlobalRef(env, cls);
    if (!bridge) return JNI_ERR;
    protectID = (*env)->GetStaticMethodID(env, bridge, "protectSocket", "(I)Z");
    if (!protectID) return JNI_ERR;
    treeID = (*env)->GetStaticMethodID(env, bridge, "queryTree", "([B)[B");
    if (!treeID) return JNI_ERR;
    fileID = (*env)->GetStaticMethodID(env, bridge, "openTreeFile", "([B)I");
    if (!fileID) return JNI_ERR;
    runtimeVM = vm;
    return JNI_VERSION_1_6;
}

// JNI is entered from Go network threads. Protect only underlay sockets.
int observerProtect(int fd) {
    JNIEnv *env = NULL;
    JavaVM *vm = runtimeVM;
    if (!vm) return 0;
    jint st = (*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6);
    if (st == JNI_EDETACHED) {
        if ((*vm)->AttachCurrentThread(vm, &env, NULL) != JNI_OK) return 0;
    } else if (st != JNI_OK) return 0;
    jboolean ok = (*env)->CallStaticBooleanMethod(env, bridge, protectID, fd);
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
        ok = JNI_FALSE;
    }
    if (st == JNI_EDETACHED && (*vm)->DetachCurrentThread(vm) != JNI_OK) return 0;
    return ok == JNI_TRUE;
}

// Called on a bounded number of WebDAV workers, never on a packet callback.
// Use byte arrays rather than JNI modified UTF-8 for Android display names.
int observerDocument(void *data, int size, void *out, int capacity) {
    JNIEnv *env = NULL;
    JavaVM *vm = runtimeVM;
    if (!vm || size <= 0 || size > 8192) return -1;
    jint st = (*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6);
    if (st == JNI_EDETACHED) {
        if ((*vm)->AttachCurrentThread(vm, &env, NULL) != JNI_OK) return -1;
    } else if (st != JNI_OK) return -1;
    int result = -1;
    jbyteArray reply = NULL;
    jbyteArray arg = (*env)->NewByteArray(env, size);
    if (!arg) goto done;
    (*env)->SetByteArrayRegion(env, arg, 0, size, (const jbyte *)data);
    if ((*env)->ExceptionCheck(env)) goto done;
    if (!out) {
        result = (*env)->CallStaticIntMethod(env, bridge, fileID, arg);
    } else {
        reply = (*env)->CallStaticObjectMethod(env, bridge, treeID, arg);
        if ((*env)->ExceptionCheck(env) || !reply) goto done;
        jsize n = (*env)->GetArrayLength(env, reply);
        if (n < 1 || n > capacity) goto done;
        (*env)->GetByteArrayRegion(env, reply, 0, n, (jbyte *)out);
        result = n;
    }
done:
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
        if (!out && result >= 0) close(result);
        result = -1;
    }
    if (reply) (*env)->DeleteLocalRef(env, reply);
    if (arg) (*env)->DeleteLocalRef(env, arg);
    if (st == JNI_EDETACHED && (*vm)->DetachCurrentThread(vm) != JNI_OK) {
        if (!out && result >= 0) close(result);
        return -1;
    }
    return result;
}

// The enrollment key never enters a JSON request, Java String or log message.
JNIEXPORT jboolean JNICALL Java_org_tailnetobserver_full_Bridge_enroll(
        JNIEnv *env, jclass cls, jbyteArray session, jbyteArray key) {
    jsize n = session ? (*env)->GetArrayLength(env, session) : 0;
    jsize count = key ? (*env)->GetArrayLength(env, key) : 0;
    if (n < 1 || n > 64 || count < 1 || count > 256) return JNI_FALSE;
    jbyte handle[64], buf[256];
    (*env)->GetByteArrayRegion(env, session, 0, n, handle);
    if ((*env)->ExceptionCheck(env)) return JNI_FALSE;
    (*env)->GetByteArrayRegion(env, key, 0, count, buf);
    jboolean ok = JNI_FALSE;
    if (!(*env)->ExceptionCheck(env) && observerEnroll(handle,n,buf,count) == 1) ok = JNI_TRUE;
    volatile jbyte *wipe = buf;
    for (size_t i = 0; i < sizeof(buf); i++) wipe[i] = 0;
    return ok;
}

JNIEXPORT jbyteArray JNICALL Java_org_tailnetobserver_full_Bridge_exchange(
        JNIEnv *env, jclass cls, jbyteArray input, jint fd) {
    jsize n = input ? (*env)->GetArrayLength(env, input) : 0;
    if (n < 2 || n > 16384) {
        if (fd >= 0) close(fd);
        return NULL;
    }
    jbyte buf[16384];
    (*env)->GetByteArrayRegion(env, input, 0, n, buf);
    if ((*env)->ExceptionCheck(env)) {
        if (fd >= 0) close(fd);
        return NULL;
    }
    char *result = observerCall(buf, n, fd);
    if (!result) return NULL;
    size_t len = strlen(result);
    jbyteArray out = len <= 2097152 ? (*env)->NewByteArray(env, (jsize)len) : NULL;
    if (out) (*env)->SetByteArrayRegion(env, out, 0, (jsize)len, (const jbyte *)result);
    memset(result, 0, len);
    free(result);
    return out;
}
