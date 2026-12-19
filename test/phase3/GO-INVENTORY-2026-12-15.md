# Phase 3 开发制品的 Go 组件核对

2026-12-15。对应 [PRD](../../PRD.md) T27、T41、T55、T56、AT24、AT28。
[工具](../../scripts/phase3-bom/main.go) · [回归](../../scripts/phase3-bom/main_test.go)
· [构建与检查](../../docs/TESTING.md) · [发布要求](../../docs/VERSIONING.md)。

## 范围与结果

对本次修复后的 17 个 Go 程序各生成一份 [CycloneDX 1.6](https://cyclonedx.org/docs/1.6/json/)
JSON 清单。在原二进制上重新生成并逐字节对照。另用 PowerShell 对实际文件或 ZIP 内的
解压数据流独立计算 SHA-256，逐一比较清单的程序摘要、目标系统、架构及 Go 1.27.4 版本。
所有 17 份核对一致。清单中有 920 条依赖记录，按输出名称和版本去重有 229 组。
同一模块可以出现在多个程序中，本地替换没有声称原始发布版本。去重数不等同于独立发行件数。

| 目标 | 程序 | Go 依赖条目 | 包含显式替换 |
| --- | --- | ---: | ---: |
| Linux Full amd64 | tailscaled、tailscale、observer-agent-full、observer-migrate | 69、61、43、1 | 0、0、1、0 |
| Mihomo Linux amd64、arm64、Windows x64 | 三种目标的独立程序 | 134、134、128 | 3、3、3 |
| Windows Full x64 | tailscaled、tailscale、observer-agent-full、observer-doctor、Observer-Desktop | 42、54、44、1、34 | 0、0、1、0、1 |
| Windows Full arm64 | 同上 | 42、54、44、1、34 | 0、0、1、0、1 |

对 Mihomo 的模块替换检查保留请求模块、请求版本和实际替换模块。
本地替换仅报告允许的逻辑模块名，不携带工作目录。第三方模块的 Go h1 校验和单列，
不充当发行文件 SHA-256。输入只取程序的构建信息，不运行程序，不收集原始编译参数。

## 独立校验与拒绝用例

用 PowerShell 7.6.9 的 JsonSchema.Net 读取官方
[1.6 主规范](https://cyclonedx.org/schema/bom-1.6.schema.json)、
[JSF](https://cyclonedx.org/schema/jsf-0.82.schema.json)和
[SPDX](https://cyclonedx.org/schema/spdx.schema.json)，按各自标识在本地注册。
先确认合法样例通过、虚构组件类型被拒绝，再离线验证 17 份清单，全部通过。
未向外部验证服务提交任何项目文件。下列摘要标识本次取用的原始规范文件。

| 文件 | SHA-256 |
| --- | --- |
| bom-1.6.schema.json | `1ebcb88a2c845ecb6ff7bee7aeabdff9422cb0347f3d6875b241bd444b7e098f` |
| jsf-0.82.schema.json | `2faf5eb3651f2ae5f46091a131770d8d847bbd121139d19c85fc7051bfa58c46` |
| spdx.schema.json | `33863a360fc4d348e183d89c1ca7aa0877f481e7eb55be2d4102a30386188a10` |

用 arm64 本机写入器检查 x64 清单，工具拒绝匹配。对已存在的 x64 清单再执行生成，
工具拒绝覆盖。竞态测试另行复核截断、错误摘要、重复成员、超限输入、非 Go 内容、
本地路径、未知替换和上下文取消。工作流已加入构建后的生成和回读，未触发远程 CI。

## Android 两个原生库的追加核对

[独立构建与验包](../phase3b/ANDROID-2026-12-15.md)完成后，直接读取两个压缩包内的
指定成员，分别检查 Go 构建信息并生成类型为 `library` 的清单。原始库与精简后的库
各有独立的字节摘要，无须将二者解压到用户指定路径。清单各自重读比对通过。
对压缩包内原生库的数据流独立计算 SHA-256，两份清单都与对应数据流吻合。

| 输入 | Go 依赖 | 本地替换 | 清单 JSON 的 SHA-256 |
| --- | ---: | ---: | --- |
| AAR 的 `jni/arm64-v8a/libgojni.so` | 132 | 4 | `dfc757bceba729568fa1c9c0eba9461e314deac034e1cea683a05b4bd099903c` |
| APK 的 `lib/arm64-v8a/libclash.so` | 132 | 4 | `698ede7f4bc9456695f565a476140b88baae8c9c912913853e31e8ffcc622b10` |

两份模块列表内容一致。每份包括 128 个带 Go 模块校验和的依赖，以及外层核心、Mihomo、
MetaCubeX Tailscale、本项目四个本地替换。即使用了 `-trimpath`，这两份原生库的替换记录
中仍有构建机路径。[移动端检查](../../scripts/phase3-bom/android.go)只比较目录关系并输出
逻辑模块名、请求版本和本地来源，不将绝对路径写入清单。清单脱敏不改变库本身，
发布前仍需用不含用户信息的受控构建目录重建并复查。

用上述相同规范另做离线校验，两份通过。将组件类型改成不合法的测试值时均被拒绝。
分别拿同一份 Windows 桌面清单对两个库回读，两次都被拒绝。再以更新后的工具重新检查
原有 17 份清单，920 条依赖的原始结果均未改变。[移动端反例](../../scripts/phase3-bom/android_test.go)
另覆盖未绑定模块、路径偏移、不同根目录、重复组件、错误版本、编译标志、错误核心和跨平台混用。
这些检查不验证补丁来源、签名、Flutter、Rust、Java 类或其余原生库的完整性。

## Windows 本机控制构建的追加核对

[追加的桌面开发程序](../phase3c/LOCAL-2026-12-15.md#本机连接控制追加验证)分别生成并复查了 Go 组件清单。
x64 和 ARM64 各有 34 个依赖组件。两个新清单的 SHA-256 依次为
`2128b895aee476aa4da119af2c2790bd0a091947519348558b1a2ade8fda7213` 和
`dd0a85198f126ecc6c46021d4de9382fcd95b226751eafd98286bbeb24122af5`。
本轮只更新同一程序的新制品记录。前端依赖、系统运行时、驱动、许可和发行清单仍需单独核对。

## 桌面监控构建的追加核对

[更新的桌面和采集器](../phase3c/LOCAL-2026-12-15.md#路径统计与采集开关追加验证)与同包的系统核心、
命令行和预检程序逐个核对 `SHA256SUMS`，再分别生成和回读组件清单。
10 个程序共 170,166,784 字节，每种架构的五份清单合计 175 条依赖记录，未按模块去重。
下列摘要对应组件清单文件。沿用原有制品计数维度，不把重建版本累加到最初 17 个程序中。

| 程序 | 每种架构的依赖数 | x64 清单 SHA-256 | ARM64 清单 SHA-256 |
| --- | ---: | --- | --- |
| observer-agent-full.exe | 44 | `0f7cc2a198a61139f0539190029a3d10d1d1da7823ea6f847b24eb45350ffc87` | `ce735b62eb6dff3ff0ba5dab45b43b4f006c404acd8657c80846723abf1014a4` |
| Observer-Desktop.exe | 34 | `6408a84de900b48f4d5b0a43d979d793f921e0e88f1b88220fea2cfee6678e1b` | `6b1afef260006bc8789be63024bf050bc131eb9908180ca654ce1ed69c081ef1` |
| observer-doctor.exe | 1 | `8288c1f27782deaef9827c83e27ecb4d7a9f0be01f317a7900b9d93353798ffe` | `36f926ab75d32efd40cabd2fa967c1e7941b06d5d99f62e45e3aa650f54049b1` |
| tailscale.exe | 54 | `d160e05fb37a8883c029d14b4ce11e9d570e5dd960138c2bce59460446c6c841` | `84bb91be8eee8bcb28203fb73e95e58e8ae5e5d9307132d790a60f086e70f544` |
| tailscaled.exe | 42 | `17e7e2d90f6dfcf10fce570e0683042ccd835a3654414eb640e095f45f0b6dae` | `da020507bc72986183db71b08075b251706bba0e5883e52368b73feab03ec169` |

## 迁移预检后的双架构制品与前端

[Windows 实测](../phase3c/LOCAL-2026-12-15.md#预检改动后的双架构复核)之后，
对本轮重建的每个程序单独计算摘要、生成并再次核对清单。下表为 Go 清单文件的 SHA-256。

| 开发程序 | 每架构条目 | x64 | ARM64 |
| --- | ---: | --- | --- |
| observer-agent-full.exe | 44 | `327571562c2d1aa91ce0f3acd56602967f19bdcd6b6030cc1b5c5ee90307d76b` | `73c776c29492f285b192fbb8f427e3217c39077ac934326cf5afebc80c875eb1` |
| Observer-Desktop.exe | 34 | `7233bb28efb586c4708659e2ea71d3a41ee0d6b8e8e2bdaf3e9889c602aadbd5` | `033cbe1efb631278794c0cd24e3c9d2e88179be31e6428fb66de34b84a6d46f7` |
| observer-doctor.exe | 1 | `4eb0bfcda63d070276bda25c803da2ee7b8b107b81078333d5069edcf7002e56` | `f39b0de19689439d05669178c5ce85cc2b0a189b605c1e8282ee8359ba715fa8` |
| tailscale.exe | 54 | `d160e05fb37a8883c029d14b4ce11e9d570e5dd960138c2bce59460446c6c841` | `84bb91be8eee8bcb28203fb73e95e58e8ae5e5d9307132d790a60f086e70f544` |
| tailscaled.exe | 42 | `17e7e2d90f6dfcf10fce570e0683042ccd835a3654414eb640e095f45f0b6dae` | `da020507bc72986183db71b08075b251706bba0e5883e52368b73feab03ec169` |

按 [ADR-0031](../../docs/adr/0031-windows-frontend-inventory.md) 另生成两份联合清单。
核对安装目录公告文件的完整内容在相应桌面程序中恰好出现一次。再核对 Vite 列出的五个
包与锁文件。两份清单各保留 34 条 Go 组件记录，另外包含以下 5 条，合计各 39 条。
仅按公告识别本次打包的组件，不将锁文件中的所有开发工具算入成品。

| 公告中的包 | 版本 | 许可标记 |
| --- | --- | --- |
| `@lucide/vue` | 1.91.0 | ISC，另保留 Feather 图标的 MIT 声明 |
| `@vue/reactivity`、`@vue/runtime-core`、`@vue/runtime-dom`、`@vue/shared` | 3.5.47 | MIT |

| 文件 | SHA-256 |
| --- | --- |
| 公告 | `d3f8f7285819d2dd0a406e3537ab9be6c2b5c3eb9f4ed139b95d9dcb19de4b1d` |
| 前端锁文件 | `ff5e016f0447328baa57603cd921a9f27e208bbbf5aa8a3282bbe5beb9343790` |
| x64 联合清单 | `c7ee18e22799555304b763c4d64df6e2d9eeb49f85d1e0daa9c6bfccc653d60a` |
| ARM64 联合清单 | `79f9864bae474149fa61150daf3d1b51454d126d348f81b519dbe8312dbb1c3e` |

独立复核两份联合清单的程序摘要、锁文件字节、公告摘要和组件字段。
以本地已核对摘要的三份规范检验上表 10 份 Go 清单、2 份联合清单和下述 2 份移动端清单，
共 14 份均符合格式。复核前合法与虚构组件类型的正反例结果符合预期。
真实开发包副本上，错架构、只给 Go 清单、公告追加字符、锁文件版本值变化、尾随数据和
仅在锁文件末尾追加空格均以 1 退出。原始与还原后均以 0 退出。另有重复字段、缺项、来源、
完整性编码、嵌套歧义和开发依赖等用例。工具包两轮竞态检查通过，覆盖率 83.6%。

## 手机实测制品的原生库

[手机实测](../phase3b/ANDROID-2026-12-15.md#android-开发包双端口实测)后，
重新从独立 AAR 和 APK 逐项读取目标库。两份 Go 清单均为 132 个条目，
摘要与本页首次 Android 清单相同。APK 的 `lib/arm64-v8a/` 下
另按 ZIP 解压后的精确字节核对以下十个库。表中摘要不代替上游版本、许可或源码追溯。

| 库 | 字节数 | SHA-256 |
| --- | ---: | --- |
| `libapp.so` | 16,122,840 | `cf6605440959f41fa742a4205484c9163c4350eddfd4b1c18afec1c1ae827faa` |
| `libbarhopper_v3.so` | 4,946,720 | `ec09597e9eb3aee0eb55ae3366da0d4ba416f5aa35a1af0b3811f50ff46743a1` |
| `libclash.so` | 78,754,864 | `c9adb8302466a2eaee457649986f0f4df5c27b4f050c1181d71599aa0bf25daf` |
| `libdartjni.so` | 131,400 | `f60856543a343b1376019370d351e16a62a715060a7e6f999bfa34b4239c4926` |
| `libdatastore_shared_counter.so` | 7,112 | `d3e48717c9aa147e0ab21063ba0e8e0211cabf8bf40b222640829519edbf58e1` |
| `libflutter.so` | 11,346,352 | `f84eed4d7f44fd61f23228c6c65ee69ca23e882e83233f9537978595a85794dd` |
| `libimage_processing_util_jni.so` | 32,528 | `0292b063fafccf734472cbb59588e756c2dbca907c72021ba6fbf126385508a2` |
| `librust_api.so` | 1,695,568 | `fd4ec0c0d57162e5d5fbc5ed1473d1e220befce69df59a03c0963215207ae37f` |
| `libsqlite3.so` | 1,732,360 | `081df67ee9ab852daea6a0679427e90fc89a0245d06f93dafe2309875c609c5c` |
| `libsurface_util_jni.so` | 4,896 | `a5c9d1928ea92ec7a94dff8cf666e7739cd734198b9f0ae1d4e28ea3c86516ba` |

## 安装器与跨平台清单复查

[最终 MSI 的文件清单](../phase3c/LOCAL-2026-12-15.md#安装器文件清单复核)与程序清单
复用同一组 CycloneDX 1.6 字段。先用新工具在原来的 4 个 Linux Full 程序、
3 个 Mihomo 程序和迁移预检后的 10 个 Windows 程序上逐字节检查旧 Go 清单，
再检查原来的两份桌面联合清单，19 份均通过。没有用本次重新编译的程序验证旧文件摘要。

本次双架构开发目录各 5 个 Go 程序，分别核对校验和、Go 清单及桌面前端声明。
每份联合清单保留 34 项原 Go 组件和 5 项 npm 记录。锁文件、公告摘要与上轮一致。

| 本轮清单 | 范围 | JSON 的 SHA-256 |
| --- | --- | --- |
| x64 桌面 | Go 和前端 | `c0f0a04816aa6e38a129923624ccf2161d26aa58d96241a1c880681f1a4b6e30` |
| ARM64 桌面 | Go 和前端 | `28a16c3ffa0cf9801dc8dde4978c77603dfa26636c83c14febc0b203a7ccb9b1` |
| x64 MSI | 15 个内嵌文件 | `658381ec6f53f33cb92966ee5d025161ec46a564fa5749ca603b45b607801d8b` |

按前述三份规范离线验证 22 份 JSON，包括 17 个程序、2 个 Android 原生库、2 份桌面
联合清单和 1 份安装器文件清单。全部通过。汇总表区分文件自身的 SHA-256 和清单文件的
SHA-256。随表与说明一并打包后再逐个解压比对，24 个文件的内容均与打包前相同。
覆盖范围有重叠，不据此累加全局依赖数。清单工具与共享文档包三轮竞态测试均通过，
覆盖率分别为 83.7% 和 93.3%。另以本地解析器检查 6 个 CI 任务的 YAML 和
Windows 任务中的 9 个 PowerShell 步骤，未触发远程工作流。

## 时限和版本修正后的清单

沿用原清单生成器，替换为[本轮 Linux 开发包](../phase3a/MIGRATION-2026-12-15.md#修正后的开发包)
与[本轮 Windows 开发包](../phase3c/LOCAL-2026-12-15.md#版本和启动状态复核)。
重新核对 4 个 Linux 程序及 10 个 Windows 程序，在相同 3 个 Mihomo 程序、
2 个 Android 原生库的清单基础上重新汇总。两份桌面联合清单各有 34 条 Go 和 5 条 npm 记录，
逐条复核锁文件与公告。x64 安装器另计 15 个文件。

| 本轮文件 | JSON 的 SHA-256 |
| --- | --- |
| x64 桌面联合清单 | `1a3c16dd3256f39e86f2b5b291d6134c6ae86c965cc04d36396f8aced681e735` |
| ARM64 桌面联合清单 | `79c58f71450c97cd3a11d20a6cee5fec5b680bcaf6678201dcb94a97e5368a3a` |
| x64 安装器文件清单 | `8edc8511a5cf9119d23ad7ae71965a3df307ac3604fd9ce6e9b941ced3301136` |

22 份 JSON 均通过同样的离线格式、组件摘要及范围核对。与说明和 `summary.csv` 一并打包，
逐项解压对照 24 项原始字节。开发资料包 `phase3-inventories-20261215-r19.zip` 共 89,994 字节，
SHA-256 为 `dbf1a4c55abed6620c7db8ac1daf2791fea3444f76732c27839a779d57952894`。
汇总表中的程序摘要对应单个可执行文件或原生库，文档摘要对应清单字节。资料包不含程序、驱动和发行签名。
本地解析 6 个 CI 任务、Windows 任务 13 个步骤中 10 段 PowerShell，未触发远程 CI。

## 解包目录核对工具加入后的清单

[本轮 x64 MSI 与双架构程序](../phase3c/LOCAL-2026-12-15.md#签名发行目录与程序文件的核对)
重新生成清单，Linux、Android 和 Mihomo 的测量对象保持不变。
10 个 Windows 程序共 170,192,384 字节，逐项核对更新后的目录摘要、Go 组件清单和前端联合清单。
对两个桌面程序均重新核对 34 项 Go 和 5 项 npm 依赖。安装器内容与新建 x64 目录交叉核对。

| 本轮文件 | JSON 的 SHA-256 |
| --- | --- |
| x64 桌面联合清单 | `7483c0a0532f808010bf4a989fbd50cfefcac3b0ca69b3c1405143dc83c61930` |
| ARM64 桌面联合清单 | `4821404d8fcb84ea8085caf1547eb5301cba27c77b157f045f77fe361dc81d86` |
| x64 安装器清单 | `5a2d1a53f9c9eb46c6fcb91ce9986157e0bc0b77b3c82cabe2b5e53a3b92213b` |

本轮开发资料包 `phase3-inventories-20261215-r21.zip` 共 90,031 字节。
SHA-256 为 `60ab5f6e3e1496016c7a38f41edc9b5f594d553ab9e1ee2a7caf0462837282fa`。
22 份 JSON 通过 CycloneDX 1.6 离线验证，包含汇总和说明的 24 个成员均已回读，
与归档前的原始内容逐字节相同。此处及上一节的资料包仅包含开发清单，未附安装程序和签名。

## 发布边界

每份清单显式声明 `incomplete`。主模块标记为开发构建，未把上游固定版本当作已经发行的
补丁版本。没有从 Go 模块表推断直接依赖关系、前端打包内容、许可结论或源码完整性。
仍需核实前端未覆盖项、Flutter/JNI、系统和原生组件、驱动与安装器的来源及再分发权限、对应源码与补丁、第三方声明、
发行签名及独立公钥。该清单集不满足全部 T55、T56、AT28 要求。
