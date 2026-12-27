package org.tailnetobserver.full;

// Only the transient phase crosses into the screen and the notification.
// Launching a browser is never proof of membership or a working VPN.
enum LoginUi {
    PREPARING("正在准备登录", "正在获取 Tailscale 登录页，请稍候。", "准备中", ""),
    REQUEST("登录页未就绪", "请检查手机网络，然后重新获取官方登录页。", "待获取", "获取登录页"),
    READY("等待登录", "请在浏览器登录 Tailscale，选择要加入的网络。", "待登录", "打开 Tailscale 登录页"),
    KEY_PENDING("正在核对设备", "入网请求已提交，正在等待 Tailscale 确认。", "核对中", ""),
    KEY_UNKNOWN("未确认入网", "请核对设备密钥是否可用。若仍未连接，停止连接后再试，或改用网页登录。", "待核对", ""),
    WAITING("等待登录结果", "请在浏览器完成登录。如果网页已显示成功，手机会自动核对，无需再次批准。", "核对中", "重新打开登录页"),
    DELAYED("仍在核对登录", "手机还没收到登录结果，正在继续核对同一申请。网页已显示成功时，请保持联网，无需重复操作。", "核对中", "重新打开登录页");

    final String title, description, step, button;

    LoginUi(String title, String description, String step, String button) {
        this.title = title;
        this.description = description;
        this.step = step;
        this.button = button;
    }

    static LoginUi from(String stage) {
        switch (stage) {
            case "request": return REQUEST;
            case "ready": return READY;
            case "keyPending": return KEY_PENDING;
            case "keyUnconfirmed": return KEY_UNKNOWN;
            case "waiting": return WAITING;
            case "delayed": return DELAYED;
            default: return PREPARING;
        }
    }

    // Read straight from the local Editable. Never turn a key into a String.
    static byte[] takeKey(CharSequence text) {
        int n = text.length();
        if (n < 35 || n > 256) return null;
        String prefix = "tskey-" + "auth-";
        int split = -1;
        for (int i = 0; i < n; i++) {
            char ch = text.charAt(i);
            if (i < prefix.length()) {
                if (ch != prefix.charAt(i)) return null;
            } else {
                if (ch == '-' && split < 0) split = i;
                if ((ch < 'A' || ch > 'Z') && (ch < 'a' || ch > 'z') &&
                        (ch < '0' || ch > '9') && ch != '-' && ch != '_') return null;
            }
        }
        if (split < prefix.length() + 4 || split > prefix.length() + 64 || n - split - 1 < 16) return null;
        byte[] input = new byte[n];
        for (int i = 0; i < n; i++) input[i] = (byte) text.charAt(i);
        return input;
    }
}
