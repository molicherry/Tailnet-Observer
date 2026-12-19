# ADR-0041 Android 主用户的应用私有目录

2026-12-16 · 开发中。依据 [PRD](../../PRD.md) D07、T40、T44、T73、AT33 和 G03，
补充 [ADR-0036](0036-embedded-enrollment.md)。

## 问题

一台 Android 10 测试机上的 FlClash 向核心传入主用户的应用文件目录。
系统用 `/data/user/0` 指向 `/data/data`。Embedded 拒绝解析后拼写不同的目录，
在发送首次申请前就无法保存机器凭据。同一应用在解析后的目录成功创建并回读合成凭据。
按原始路径重试无法解决此问题。无条件跟随链接会接受应用或配置创建的重定向。

## 决策

仅在 Android 识别上述系统别名。只接受主用户普通应用自身的 `files` 子树，
核对系统链接的所有者、直接目标、完整后缀和两种路径上每一级目录的身份与所有者。
应用 UID 范围以 Android [起始值](https://developer.android.com/reference/android/os/Process#FIRST_APPLICATION_UID)
与[终止值](https://developer.android.com/reference/android/os/Process#LAST_APPLICATION_UID)为准。
不接受应用树中的额外链接、其他用户的别名或任何人均可写的目录。核验失败即停止。

后续仍使用已核对的规范目录。沿用原有私有目录与文件权限检查、独占创建、绑定与队列隔离。
不更改宿主的 Tailscale 状态路径、配置解析、Flutter 界面、VPN 或网络行为。
普通规范路径和 Windows 的同目录大小写处理不变。

## 验证与回退

对照同一应用的默认目录、显式主用户路径与规范路径。用合成身份检查首次创建、回读和队列
路径。拒绝应用自建链接、替换的私有子目录、错误所有者及不一致的目录身份。实网上报、
撤销、未 root 设备和生命周期继续单列。回退代码时保留原有文件，不移动或复制机器凭据。
