package org.tailnetobserver.full;

import android.net.VpnService;
import android.os.ParcelFileDescriptor;
import org.json.JSONObject;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;

// The native library owns a single Full node. Only the service worker may
// operate it. Version is safe before activation and starts no backend.
final class Bridge {
    static volatile VpnService service;
    private static final boolean loaded;
    static {
        boolean ok;
        try { System.loadLibrary("observer"); ok = true; }
        catch (LinkageError e) { ok = false; }
        loaded = ok;
    }
    private Bridge() {}
    private static native byte[] exchange(byte[] data, int fd);
    private static native boolean enroll(byte[] session, byte[] key);

    static boolean submitKey(String session, byte[] key) {
        try {
            return loaded && session != null && !session.isEmpty() && session.length() <= 64 &&
                    key.length > 0 && key.length <= 256 && enroll(session.getBytes(StandardCharsets.US_ASCII), key);
        } catch (LinkageError | RuntimeException failure) {
            return false;
        } finally {
            Arrays.fill(key, (byte) 0);
        }
    }
    private static boolean protectSocket(int fd) {
        VpnService s = service;
        return s != null && s.protect(fd);
    }
    private static byte[] queryTree(byte[] input) {return ShareTree.metadata(input);}
    private static int openTreeFile(byte[] input) {return ShareTree.file(input);}
    static String transfer(String value, ParcelFileDescriptor file) throws Exception {
        if (!loaded || file==null) return "failed";
        android.system.StructStat st=android.system.Os.fstat(file.getFileDescriptor());
        if(!android.system.OsConstants.S_ISREG(st.st_mode) || st.st_nlink!=1)return "failed";
        byte[] data=new JSONObject().put("Action","file").put("Value",value).toString().getBytes(StandardCharsets.UTF_8);
        if(data.length>16384)return "failed";
        return invoke(data,file.detachFd());
    }
    static String call(String action) { return call(action, "", null); }
    static String call(String action, String value, JSONObject link) {
        try {
            JSONObject cmd = new JSONObject().put("Action", action).put("Value", value).put("Link", link);
            return invoke(cmd.toString().getBytes(StandardCharsets.UTF_8), -1);
        } catch (Exception e) { return "failed"; }
    }
    // The VPN descriptor changes owner exactly once and is not retained by
    // the Activity. The native side closes even stale or rejected descriptors.
    static boolean attach(ParcelFileDescriptor pfd, long id) throws IOException {
        if (!loaded || pfd == null || id <= 0) return false;
        byte[] data = ("{\"Action\":\"attach\",\"ID\":" + id + "}").getBytes(StandardCharsets.UTF_8);
        return "ok".equals(invoke(data, pfd.detachFd()));
    }
    private static String invoke(byte[] data, int fd) {
        if (!loaded) return "failed";
        byte[] out = exchange(data, fd);
        if (out == null) return "failed";
        try { return new String(out, StandardCharsets.UTF_8); }
        finally { Arrays.fill(out, (byte) 0); }
    }
}
