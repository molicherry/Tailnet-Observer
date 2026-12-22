<script setup lang="ts">
import { ui } from './locale'
import { computed, ref } from 'vue'
import { ArrowRight, Check, Eye, EyeOff, Fingerprint, KeyRound, LockKeyhole, RefreshCw, ShieldCheck, UserRound } from '@lucide/vue'
import type { Session } from './api'

const props = defineProps<{ session: Session | null; busy: boolean; error: string; secure: boolean; remaining: number; retryLogout: boolean }>()
const emit = defineEmits<{ check: []; submit: [name: string, password: string] }>()
const first = computed(() => props.session?.state === 'setup')
const waiting = computed(() => props.session?.state === 'waiting')
const approvalCommand = computed(() => {
  const fingerprint = props.session?.fingerprint
  if (!waiting.value || typeof fingerprint !== 'string' || !/^[a-f0-9]{32}$/.test(fingerprint)) return ''
  return 'runuser -u observer-server -- /usr/local/bin/observer-server web-approve /var/lib/observer-server ' + fingerprint
})
const countdown = computed(() => Math.floor(props.remaining / 60) + ui(' 分 ') + String(props.remaining % 60).padStart(2, '0') + ui(' 秒'))
const username = ref('')
const password = ref('')
const repeat = ref('')
const reveal = ref(false)
const validation = ref('')
function submit() {
  validation.value = ''
  if (!/^[a-zA-Z0-9][a-zA-Z0-9._-]{2,31}$/.test(username.value)) {
    validation.value = ui('用户名需为 3–32 位字母、数字、点、下划线或短横线，以字母或数字开头。')
  } else if (!password.value.trim() || [...password.value].length < 12 || [...password.value].length > 128) {
    validation.value = ui('请使用 12–128 个字符的密码。')
  } else if (first.value && password.value !== repeat.value) {
    validation.value = ui('两次输入的密码不一致。')
  } else {
    emit('submit', username.value, password.value)
    reveal.value = false
    password.value = ''
    repeat.value = ''
  }
}
</script>

<template>
  <main class="access">
    <div class="welcome">
      <div class="brand"><img src="/observer.svg" alt="" width="36" height="36">Tailnet Observer</div>
      <div class="map-art" aria-hidden="true">
        <svg viewBox="0 0 540 312" fill="none">
          <g stroke="#94d5b9" stroke-opacity=".19">
            <ellipse cx="270" cy="156" rx="252" ry="123" transform="rotate(-13 270 156)"/>
            <ellipse cx="270" cy="156" rx="184" ry="94" transform="rotate(-13 270 156)"/>
            <ellipse cx="270" cy="156" rx="116" ry="65" transform="rotate(-13 270 156)"/>
          </g>
          <g stroke="#b3eb93" stroke-width="1.5" stroke-linecap="round">
            <path d="M76 114 270 156 427 51M270 156l105 70"/>
            <path d="M136 273 270 156 511 146M270 156 190 81" stroke-dasharray="3 6" opacity=".7"/>
          </g>
          <g fill="#aceda3" stroke="#214849" stroke-width="6">
            <circle cx="76" cy="114" r="11"/><circle cx="427" cy="51" r="10"/><circle cx="375" cy="226" r="10"/>
            <circle cx="136" cy="273" r="8"/><circle cx="511" cy="146" r="9"/><circle cx="190" cy="81" r="7"/>
          </g>
          <circle cx="270" cy="156" r="41" fill="#a9e57f" opacity=".12"/>
          <circle cx="270" cy="156" r="28" fill="#a9e57f" opacity=".15"/>
          <circle cx="270" cy="156" r="16" fill="#b3ee80" stroke="#315c50" stroke-width="5"/>
        </svg>
      </div>
      <div class="welcome-copy">
        <div class="eyebrow"><span class="dot"></span> {{ session?.read_only ? 'READ-ONLY ACCESS' : 'TAILNET OBSERVER' }}</div>
        <h1>{{ ui('看清每一条可见链路。') }}</h1>
        <p>{{ ui('从一台设备出发，查看 Tailnet 节点、活动路径和采集状态。') }}</p>
      </div>
    </div>
    <section class="access-panel">
      <div class="access-card">
        <span class="icon-tile large"><Fingerprint v-if="waiting"/><KeyRound v-else/></span>
        <h2>{{ retryLogout ? ui('退出登录') : !session ? (error ? ui('连接中断') : ui('正在连接面板')) : waiting ? ui('授权此浏览器') : first ? ui('创建管理员账户') : ui('登录监控面板') }}</h2>
        <p v-if="waiting && !approvalCommand" class="error" role="alert">{{ ui('指纹格式异常，请重新检查。') }}</p>
        <template v-else-if="waiting && session">
          <p class="subtle">{{ ui('首次设置需要服务器授权。请在可信终端核对下方浏览器指纹。授权生效后会自动进入账户设置。') }}</p>
          <div class="fingerprint">
            <span>{{ ui('浏览器指纹 ·') }} {{ countdown }}{{ ui('后更新') }}</span><code>{{ session.fingerprint }}</code>
          </div>
          <details>
            <summary>{{ ui('服务器管理员操作说明') }}</summary>
            <p>{{ ui('核对完整指纹后，在 Linux 服务器的 root 终端执行整行命令。默认安装使用 runuser 切换到 observer-server 服务账户。授权最长有效 10 分钟。') }}</p>
            <textarea class="command" rows="5" readonly :aria-label="ui('授权命令')" :value="approvalCommand"></textarea>
            <a class="text-link" :href="'data:text/plain;charset=utf-8,' + encodeURIComponent(approvalCommand + '\n')" download="observer-web-approve.txt">{{ ui('下载命令文本') }}</a>
          </details>
        </template>
        <template v-else-if="session">
          <p class="subtle" v-if="first"><Check :size="16"/> {{ ui('浏览器已获授权。请在') }} {{ countdown }}{{ ui('内设置登录凭据。') }}</p>
          <p v-else-if="session?.read_only" class="subtle">{{ ui('可查看节点、链路、历史和基础诊断。') }}</p>
          <p v-else class="subtle">{{ ui('使用此 Observer Server 的本地账户继续。') }}</p>
          <form @submit.prevent="submit">
            <label for="name">{{ ui('用户名') }}</label>
            <div class="input-shell"><UserRound/><input id="name" v-model="username" autocomplete="username" maxlength="32" :placeholder="first ? ui('3–32 位，以字母或数字开头') : ui('输入用户名')" required></div>
            <label for="password">{{ ui('密码') }}</label>
            <div class="input-shell">
              <LockKeyhole/><input id="password" v-model="password" :type="reveal ? 'text' : 'password'" :autocomplete="first ? 'new-password' : 'current-password'" :placeholder="first ? ui('12–128 个字符') : ui('输入密码')" required>
              <button class="icon-button" type="button" :aria-label="reveal ? ui('隐藏密码') : ui('显示密码')" @click="reveal = !reveal"><EyeOff v-if="reveal"/><Eye v-else/></button>
            </div>
            <template v-if="first">
              <label for="repeat">{{ ui('确认密码') }}</label>
              <div class="input-shell"><LockKeyhole/><input id="repeat" v-model="repeat" type="password" autocomplete="new-password" :placeholder="ui('再次输入密码')" required></div>
            </template>
            <button type="submit" class="primary" :disabled="busy">{{ busy ? ui('正在验证…') : first ? ui('创建账户并进入') : ui('登录') }}<ArrowRight/></button>
          </form>
        </template>
        <p v-if="validation || error" class="error" role="alert">{{ validation || error }}</p>
        <button v-if="waiting || !session" class="outline wide" :disabled="busy" @click="emit('check')">
          <RefreshCw :class="{ spin: busy }"/>{{ busy ? ui('正在检查') : retryLogout ? ui('重试退出') : ui('重新检查') }}
        </button>
        <div class="access-notice">
          <ShieldCheck/>
          <div v-if="session?.read_only"><strong>{{ ui('公网只读 · HTTPS') }}</strong>
            <p>{{ ui('请使用独立的只读账号登录。请勿输入私网管理员密码或采集器凭据。') }}</p>
          </div>
          <div v-else-if="session"><strong>{{ ui('仅限 Tailnet 私网 ·') }} {{ secure ? 'HTTPS' : 'HTTP' }}</strong>
            <p>{{ secure ? ui('请确认私网连接、域名与证书有效。') : ui('连接由 WireGuard 保护，HTTP 不提供独立 TLS 验证。请仅在可信设备上确认 Tailnet 连接和目标地址后使用。') }}</p>
          </div>
          <div v-else><strong>{{ ui('监控面板') }}</strong><p>{{ ui('连接后请先确认当前访问方式。') }}</p></div>
        </div>
      </div>
    </section>
  </main>
</template>
