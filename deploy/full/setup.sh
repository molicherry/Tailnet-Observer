#!/bin/sh
# Install the same Observer client for both systemd paths. No VPN transition here.
set -eu
set -f
PATH=/usr/sbin:/usr/bin:/sbin:/bin
LC_ALL=C
export PATH LC_ALL
umask 077
fail() { printf '%s\n' "$1" >&2; exit 1; }
usage() {
  printf '%s\n' 'Tailnet Observer · Linux Full x86_64' \
    'sh ./setup.sh check     只读检查（默认）' \
    'sh ./setup.sh check-clean         仅检查能否全新安装，不检查或尝试迁移' \
    'sh ./setup.sh prepare             全新安装，准备程序、账号和单元' \
    'sh ./setup.sh prepare-migration   已有同版原版，准备保留配置的迁移' \
    'sh ./setup.sh prepare-relogin     已有兼容原版，明确选择新身份' \
    'sh ./setup.sh check-update        只读核实已安装版本、配对签名与服务' \
    'sh ./setup.sh prepare-update      从独立控制台准备私有试用副本与恢复程序' \
    '以上操作均不启停 VPN。升级见 README.md，迁移见 MIGRATION.md。'
}
[ "$#" -le 1 ] || { usage >&2; exit 2; }
action=${1-check}
case "$action" in
  check|check-clean|prepare|prepare-migration|prepare-relogin|check-update|prepare-update) ;;
  -h|--help) usage; exit 0 ;;
  *) usage >&2; exit 2 ;;
esac
[ "$(uname -s)" = Linux ] && [ "$(uname -m)" = x86_64 ] || fail '需要 Linux x86_64。'
[ "$(id -u)" = 0 ] || fail '请用 root 在已核验、独立解压的目录中执行。'
for tool in systemctl stat cmp getent useradd install sha256sum dirname cat mkdir chown chmod ln runuser; do
  command -v "$tool" >/dev/null || fail "缺少程序 $tool"
done
[ -d /run/systemd/system ] || fail '需要运行中的 systemd。容器部署请看 README.md。'
[ -x /usr/sbin/nologin ] || fail '缺少 /usr/sbin/nologin。'
here=$(CDPATH='' cd -P -- "$(dirname -- "$0")" && pwd -P)
cd "$here"
dest=/opt/observer-full
vpn=/var/lib/observer-tailscaled
agent=/var/lib/observer-agent-full
units=/etc/systemd/system
core=observer-tailscaled.service
writer=observer-agent-full.service

missing() { [ ! -e "$1" ] && [ ! -L "$1" ]; }
trusted_dir() {
  [ -d "$1" ] && [ ! -L "$1" ] || fail '需要真实目录，不接受链接或缺失的父目录。'
  case "$(stat -c %u:%a -- "$1")" in
    0:700|0:750|0:755) ;;
    *) fail '目录须由 root 持有且仅 root 可写。请按 README.md 在独立目录重新解压。' ;;
  esac
}
# The downloaded archive must already have been checked against a trusted
# digest. Copy only these paths, in the exact order emitted by the builder.
files='bin/tailscaled bin/tailscale bin/observer-agent-full bin/observer-migrate bin/tailnet-observer
BUILD.txt licenses/LICENSE licenses/NOTICE licenses/Go-LICENSE licenses/Tailscale-LICENSE licenses/Tailscale-PATENTS licenses/tailscale.md
README.md MIGRATION.md systemd/observer-tailscaled.service systemd/observer-agent-full.service
systemd/observer-migrate-recover.service systemd/observer-migrate-recover.timer
.dockerignore Dockerfile compose.yaml preflight.sh check-full.sh setup.sh client.py tailnet-observer.desktop'
verify_files() {
  for d in . bin licenses systemd; do trusted_dir "$d"; done
  for f in $files SHA256SUMS; do
    [ -f "$f" ] && [ ! -L "$f" ] || fail "文件缺失或类型不符 $f"
    case "$(stat -c %u:%a:%h -- "$f")" in
      0:600:1|0:640:1|0:644:1|0:700:1|0:750:1|0:755:1) ;;
      *) fail "文件所有者、权限或链接数不符合要求 $f" ;;
    esac
  done
  # Intentional word splitting of the fixed list above. Globbing is off.
  sha256sum -- $files | cmp -s - SHA256SUMS || fail '文件与安装清单不一致。'
}
verify_files
for d in /opt /var /var/lib /etc /etc/systemd "$units" /usr /usr/local /usr/local/bin; do trusted_dir "$d"; done
case "$action" in
  check-update) exec ./bin/observer-migrate update check ;;
  prepare-update) exec ./bin/observer-migrate update prepare --recovery-console ;;
esac
if [ "$action" = check ] && ! missing "$dest"; then
  printf '%s\n' '已发现现有安装。请先核实服务与历史记录。已取得本机版本对应的升级签名时，可用 sh ./setup.sh check-update 做只读预检。'
  exit 1
fi
missing /usr/local/bin/tailnet-observer || fail '客户端入口已存在。请核对来源，不会覆盖。'
launcher=/usr/local/share/applications/tailnet-observer.desktop
for d in /usr/local/share /usr/local/share/applications; do
  if ! missing "$d"; then trusted_dir "$d"; fi
done
missing "$launcher" || fail '已有同名桌面入口。请核对来源，不会覆盖。'
missing /run/tailnet-observer-echo-v1 || fail '已有其他采集会话或遗留记录。请先核对。'
for p in "$dest" "$vpn" "$agent" /var/lib/observer-migrate /opt/observer-full-updates; do
  missing "$p" || fail '检测到 Full 程序或历史目录。请保留现场，不能重复准备。'
done
check_unit() {
  load=$(systemctl show "$1" --property=LoadState --value) || fail '无法核对服务管理器。'
  [ "$load" = not-found ] && missing "$units/$1" && missing "$units/$1.d" &&
    missing "/run/systemd/system/$1.d" && missing "/usr/lib/systemd/system/$1.d"
}
for u in "$core" "$writer" observer-migrate-recover.service observer-migrate-recover.timer; do
  check_unit "$u" || fail '检测到已有 Full 单元或覆盖配置。请勿重复安装。'
done
existing=no
for p in /var/lib/tailscale /etc/default/tailscaled /etc/tailscale /run/tailscale; do
  missing "$p" || existing=yes
done
if command -v tailscale >/dev/null || command -v tailscaled >/dev/null; then existing=yes; fi
for u in tailscaled.service tailscaled.socket; do check_unit "$u" || existing=yes; done
install_units="$core $writer"
if [ "$existing" = yes ]; then
  case "$action" in
    prepare|check-clean) fail '检测到原版或已有状态。不能全新安装。请用 sh ./setup.sh check 查看可用的迁移方式。' ;;
  esac
  printf '%s\n' '发现原版程序、服务或状态。保留原程序并只读检查，不会自动切换。'
  if [ "$action" = check ]; then
    if ./bin/observer-migrate check-original --preserve; then
      printf '%s\n' '支持同机保留身份预检。准备命令为 sh ./setup.sh prepare-migration'
    else
      printf '%s\n' '无法确认保留身份条件。只检查独立登录条件，不自动改用新身份。'
      ./bin/observer-migrate check-original || fail '两种迁移的预检均未通过。请保留原版。'
      printf '%s\n' '需要接受重新登录和新节点。确认后可用 sh ./setup.sh prepare-relogin'
    fi
  elif [ "$action" = prepare-migration ]; then
    ./bin/observer-migrate check-original --preserve
  else
    ./bin/observer-migrate check-original
  fi
  install_units="$install_units observer-migrate-recover.service observer-migrate-recover.timer"
else
  case "$action" in prepare-migration|prepare-relogin) fail '未发现原版。请用 sh ./setup.sh prepare 准备全新安装。' ;; esac
  sh ./preflight.sh audit
fi
for db in passwd group; do
  if getent "$db" observer-full >/dev/null; then
    fail '已存在同名账号或组，不会复用。'
  else
    [ "$?" = 2 ] || fail '无法检查本机账号和组。'
  fi
done
if [ "$action" = check ] || [ "$action" = check-clean ]; then
  if [ "$existing" = no ]; then printf '%s\n' '可全新安装。执行 sh ./setup.sh prepare 准备。'; fi
  printf '%s\n' '只读检查通过，尚未安装或切换。'
  exit 0
fi

# Claim the destination exclusively. Never delete an old installation,
# user, service or state on failure. The files stay stopped for inspection.
step='创建程序目录'
trap 'rc=$?; if [ "$rc" -ne 0 ]; then printf "准备中断于%s。未请求启动服务，请保留现场并核对已创建的文件。\n" "$step" >&2; fi' EXIT
mkdir -m 0700 "$dest"
for d in bin licenses systemd; do mkdir -m 0755 "$dest/$d"; done
step='安装并复核文件'
for f in $files SHA256SUMS; do
  case "$f" in bin/*|*.sh) mode=0755 ;; *) mode=0644 ;; esac
  install -o root -g root -m "$mode" -- "$f" "$dest/$f"
done
cd "$dest"
verify_files
step='准备独立状态目录'
mkdir -m 0700 "$vpn"
if [ "$existing" = yes ]; then
  mkdir -m 0700 /var/lib/observer-migrate
else
  sh ./preflight.sh start
fi
step='准备专用采集账号'
useradd --system --user-group --no-create-home --home-dir "$agent" --shell /usr/sbin/nologin observer-full
mkdir -m 0700 "$agent"
chown observer-full:observer-full "$agent"
chmod 0755 "$dest"
step='安装服务单元'
for u in $install_units; do
  check_unit "$u" || fail '准备期间发现同名单元，停止写入。'
  (set -C; cat "systemd/$u" > "$units/$u")
  chmod 0644 "$units/$u"
  cmp -s "systemd/$u" "$units/$u" || fail '服务单元复核未通过。'
done
step='重新读取服务单元'
systemctl daemon-reload
for u in $install_units; do
  want=disabled
  if [ "$u" = observer-migrate-recover.service ]; then want=static; fi
  overrides=$(systemctl show "$u" -p DropInPaths --value) || fail '无法复核服务覆盖配置。'
  [ "$(systemctl show "$u" -p FragmentPath --value)" = "$units/$u" ] &&
    [ "$(systemctl show "$u" -p LoadState --value)" = loaded ] &&
    [ "$(systemctl show "$u" -p ActiveState --value)" = inactive ] &&
    [ "$(systemctl show "$u" -p UnitFileState --value)" = "$want" ] &&
    [ -z "$overrides" ] ||
    fail '请核实服务路径、覆盖配置、启用和运行状态。'
done
step='注册客户端入口'
ln -sT "$dest/bin/tailnet-observer" /usr/local/bin/tailnet-observer
for d in /usr/local/share /usr/local/share/applications; do
  if missing "$d"; then mkdir -m 0755 "$d"; fi
  trusted_dir "$d"
done
ln -sT "$dest/tailnet-observer.desktop" "$launcher"
printf '%s\n' '已准备 Tailnet Observer。未启动新服务，未改变现有 VPN。可运行 tailnet-observer help。'
if [ "$existing" = yes ]; then
  printf '%s\n' '请按 MIGRATION.md 在独立控制台启用恢复定时器，完成预检后再决定是否切换。'
else
  printf '%s\n' '请按 README.md 启动 Full、登录并单独注册采集器。'
fi
