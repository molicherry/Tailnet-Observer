<script setup lang="ts">
import { ChevronRight, Fingerprint, PanelBottomClose } from '@lucide/vue'

defineProps<{ managed: boolean; tray: boolean; unattended?: boolean }>()
</script>

<template>
  <section class="tray-info" aria-labelledby="closing">
    <h3 id="closing"><PanelBottomClose/>关闭窗口与退出</h3>
    <dl class="explanations">
      <div>
        <dt>关闭窗口</dt>
        <dd>{{ tray ? '托盘已就绪。点 × 隐藏窗口，采集和已启动的共享继续。右键点击 Tailnet Observer 托盘图标可重新打开。'
          : '暂未检测到托盘。请保留窗口，以免中断采集和共享。' }}</dd>
      </div>
      <div>
        <dt>退出 Observer</dt>
        <dd>退出会停止本窗口的采集和共享，VPN 由系统服务维持。需要断开 VPN 时，请在本机概览中操作。</dd>
      </div>
      <div>
        <dt>注销 Windows</dt>
        <dd>{{ unattended === undefined ? '暂未核实无人值守设置，注销后能否保持连接尚不确定。'
          : unattended ? '无人值守已开启，注销 Windows 后服务仍可保持连接。' : '无人值守未开启，注销 Windows 后 VPN 可能断开。' }}</dd>
      </div>
      <div v-if="managed">
        <dt>官方托盘</dt>
        <dd>Windows Full 正在管理 VPN。如果还看得到 Tailscale 图标，可以在官方托盘菜单选 Exit。请勿手动卸载原版。需要登录时启动 Observer，请打开完整安装向导选择「登录时启动」。</dd>
      </div>
    </dl>
  </section>
  <section class="help-topics" aria-labelledby="reading">
    <h3 id="reading"><Fingerprint/>如何判读检查结果</h3>
    <details>
      <summary>怎样让监控自动采集？<ChevronRight/></summary>
      <p>首次获批并开始采集后，选择「开启自动采集」或「保持手动」。以后可在「监控采集」中修改「随客户端启动采集」。这个选择只对当前用户、账号和接收端的本次授权生效。</p>
      <p>退出后采集会停止。再次打开时要先核实服务端授权，只恢复被动采集。主动测量和文件共享需要单独开启。若希望登录 Windows 时启动托盘，请在完整安装向导中单独开启「登录时启动」。</p>
    </details>
    <details>
      <summary>怎样更换监控接收端或切回原地址？<ChevronRight/></summary>
      <p>停止本次采集，在「监控采集 → 配置监控」中填写新地址。请在新面板核对并批准。只有新接收端确认注册后，客户端才会改用新目标。请再核对最近批次回执和服务端首报。</p>
      <p>新旧接收端分别保存授权和待发数据。要切回原目标，填写原地址并保持「重新申请」未勾选。原面板和授权需要仍然可用。更换目标后单独确认自动采集设置。</p>
    </details>
    <details>
      <summary>怎样更新客户端或改为独立安装？<ChevronRight/></summary>
      <p>双击新版完整安装包，选择「更新并打开」。向导先核对文件，再请当前用户的旧客户端退出。请先完成文件传输和弹窗操作。系统 VPN 继续运行。更新后可在「监控采集」和「文件与共享」恢复需要的任务。</p>
      <p>全新安装已独立运行。迁移后请在完整向导查看安装方式。若仍保留原版，请从「转为独立安装」检查条件。仅在确认转换后才移除官方安装，期间 VPN 和远程桌面可能中断。转换前请准备系统快照和独立控制台。</p>
    </details>
    <details>
      <summary>设备在线，为什么看不到活跃连接？<ChevronRight/></summary>
      <p>在线状态来自控制服务，活跃状态来自本机核心。对端连接只列出活跃、最近 15 分钟有握手或发送记录、或本次区间有收发的设备。「网络设备」直接显示清单，可按名称、地址或状态筛选。上方统计不含本机，密钥过期的设备单独计数。</p>
      <p>在「网络设备」选择「活跃」即可查看本机当前通信的设备。也可以直接搜索「直连」「中继」或「DERP」。只有活跃且有证据时才标出路径。</p>
    </details>
    <details>
      <summary>路径未确认或收发显示横线是什么意思？<ChevronRight/></summary>
      <p>横线表示缺少可核实的数据。活跃路径按本机核心报告或明确的端点分类，排除密钥已过期的设备。仅有首选 DERP 区域时，路径仍未确认。</p>
      <p>收发量取自两次可比采样，仅汇总计数连续的对端。当前路径可能与采样期间不同。ICMP 探测丢包率仅反映测量结果。</p>
      <p>在「对端连接」选择「路径事件」，可查看近 15 分钟内每台设备最多 3 条本机记录。点击记录即可展开对应设备。同一时刻的相同记录合并计数。切换到中继仍可正常通信。</p>
    </details>
    <details>
      <summary>已连接，为什么看板没有新数据？<ChevronRight/></summary>
      <p>服务、VPN 和采集任务分别检查。监控采集只跟踪本窗口启动的任务，授权显示最近一次核实的状态。批次回执记录本机收到确认的时间，最新样本是否送达请到 Observer 看板核对。</p>
    </details>
    <details>
      <summary>如何核对版本、签名和只读状态？<ChevronRight/></summary>
      <p>核心版本由本机服务报告，升级状态只反映本机条件。客户端未联网查询新版。更新桌面组件请使用已验签的完整安装包。</p>
      <p>本机检查只核对程序目录中的驱动文件和缓存签名，无法据此确认驱动已加载。若当前只读，请检查服务、驱动、登录状态和操作权限。服务自动启动与账号无人值守需分别确认。</p>
    </details>
  </section>
</template>
