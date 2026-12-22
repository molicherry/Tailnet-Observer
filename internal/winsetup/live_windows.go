//go:build windows && amd64

package winsetup

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/migrationcheck"
	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull/trialapi"
	"golang.org/x/sys/windows"
)

var (
	errLiveCheck    = errors.New("one or more original checks failed")
	errRuntimeStamp = errors.New("unsupported original runtime stamp")
	errAdapter      = errors.New("original adapter unavailable")
	errAddresses    = errors.New("original adapter addresses unavailable")
	// Only the numeric version escapes the collector. Never print arbitrary
	// suffixes, even if the daemon claimed them as part of its version.
	stockStamp = regexp.MustCompile(`^(1\.(?:0|[1-9][0-9]{0,2})\.(?:0|[1-9][0-9]{0,2}))(-[1-9][0-9]{0,3})?(-t[0-9a-f]{7,40}(-g[0-9a-f]{7,40})?)?$`)
)

func runtimeStamp(version string) (label string, revision bool) {
	m := stockStamp.FindStringSubmatch(version)
	if m == nil {
		return "未识别", false
	}
	return m[1] + m[2], m[2] != ""
}

// VER03 explains the measured revision. It never overrides a failed
// VER02 or authorizes a particular on-disk recovery operator.
const (
	msi1066Service = release.WindowsStock1066Service
	msi1066Stamp   = release.WindowsStock1066Stamp
)

func (r *diagnosticLog) explainRevision(file, digest string, a, b localSample) {
	if a.stateErr != nil || b.stateErr != nil || file != "1.106.6" || a.state.Version != msi1066Stamp || b.state.Version != msi1066Stamp {
		return
	}
	if digest == msi1066Service {
		r.note("VER03", "服务文件与已核对的官方 Windows x64 1.106.6 安装包一致。额外修订号来自该发行包，无需重新登录。")
	} else {
		r.note("VER03", "服务文件与已核对的 Windows x64 1.106.6 样本不同。仅凭版本号无法确认具体构建。")
	}
}

// These structures exist only for two consecutive reads. Neither raw object
// can be formatted or returned by the public diagnostic entry point.
type localSample struct {
	state                          migrationcheck.Status
	prefs                          migrationcheck.Preferences
	kernel                         []netip.Addr
	stateErr, prefsErr, adapterErr error
}

func readPrivate(ctx context.Context, rt http.RoundTripper, path string, dst any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if path != "status?peers=false" && path != "prefs" {
		return windowsfull.ErrUnattendedQuery
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://local-tailscaled.sock/localapi/v0/"+path, nil)
	if err != nil {
		return windowsfull.ErrUnattendedQuery
	}
	resp, err := rt.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		return windowsfull.ErrUnattendedQuery
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	defer clear(data)
	if resp.Body.Close() != nil || err != nil || resp.StatusCode != http.StatusOK || len(data) > limit || ctx.Err() != nil || json.Unmarshal(data, dst) != nil {
		return windowsfull.ErrUnattendedQuery
	}
	return nil
}

func localPrefs(ctx context.Context, rt http.RoundTripper) (migrationcheck.Preferences, error) {
	var p struct {
		migrationcheck.Preferences
		WantRunning, LoggedOut *bool
	}
	if err := readPrivate(ctx, rt, "prefs", &p); err != nil {
		return migrationcheck.Preferences{}, err
	}
	if p.WantRunning == nil || p.LoggedOut == nil {
		return migrationcheck.Preferences{}, windowsfull.ErrUnattendedQuery
	}
	p.Preferences.WantRunning, p.Preferences.LoggedOut = *p.WantRunning, *p.LoggedOut
	return p.Preferences, nil
}

func readAdapter(ctx context.Context) ([]netip.Addr, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	nic, err := net.InterfaceByName("Tailscale")
	if err != nil || nic.Flags&net.FlagUp == 0 {
		return nil, errAdapter
	}
	addrs, err := nic.Addrs()
	if err != nil {
		return nil, errAddresses
	}
	var ips []netip.Addr
	for _, a := range addrs {
		if prefix, e := netip.ParsePrefix(a.String()); e == nil {
			ips = append(ips, prefix.Addr())
		}
	}
	return ips, ctx.Err()
}

func sampleOriginal(ctx context.Context, rt http.RoundTripper, adapter func(context.Context) ([]netip.Addr, error)) localSample {
	var a localSample
	a.stateErr = readPrivate(ctx, rt, "status?peers=false", &a.state)
	a.prefs, a.prefsErr = localPrefs(ctx, rt)
	if ctx.Err() == nil {
		a.kernel, a.adapterErr = adapter(ctx)
	} else {
		a.adapterErr = ctx.Err()
	}
	return a
}

func samePeer(a, b migrationcheck.Status) bool {
	if a.Self == nil || b.Self == nil || a.CurrentTailnet == nil || b.CurrentTailnet == nil {
		return false
	}
	left, right := a.Self, b.Self
	ta, tb := slices.Clone(left.Tags), slices.Clone(right.Tags)
	slices.Sort(ta)
	slices.Sort(tb)
	return left.ID == right.ID && a.CurrentTailnet.StableID == b.CurrentTailnet.StableID &&
		left.HostName == right.HostName && left.DNSName == right.DNSName && left.UserID == right.UserID && slices.Equal(ta, tb)
}

func samePolicy(a, b migrationcheck.Preferences) bool {
	return a.ForceDaemon == b.ForceDaemon && a.CorpDNS == b.CorpDNS && a.RouteAll == b.RouteAll &&
		a.ShieldsUp == b.ShieldsUp && a.RunSSH == b.RunSSH
}

func windowsAddresses(ips []netip.Addr) ([]netip.Addr, bool) {
	out := slices.Clone(ips)
	slices.SortFunc(out, netip.Addr.Compare)
	for i, ip := range out {
		if ip.Zone() != "" || ip.Is4In6() || i > 0 && out[i-1] == ip {
			return nil, false
		}
	}
	return out, len(out) > 0
}

func (r *diagnosticLog) live(first, second localSample, file string, now time.Time) {
	r.measuredLive(first, second, file, "", now)
}

func (r *diagnosticLog) measuredLive(first, second localSample, file, digest string, now time.Time) {
	a, b := first.state, second.state
	p, q := first.prefs, second.prefs
	haveState := first.stateErr == nil && second.stateErr == nil
	havePrefs := first.prefsErr == nil && second.prefsErr == nil
	haveAdapter := first.adapterErr == nil && second.adapterErr == nil
	if !haveState {
		r.fail("API01", "无法从已核实的原版服务取得两次本机状态。节点、版本与地址未核实。", windowsfull.ErrUnattendedQuery)
	} else {
		r.good("API01", "已读取两次本机状态，不包含其他节点。")
		label, patch := runtimeStamp(a.Version)
		base, _, _ := strings.Cut(a.Version, "-")
		switch {
		case a.Version != b.Version:
			r.fail("VER02", "两次读取的服务版本不同。请等原版更新结束后再检查。", errChanged)
		case release.WindowsRevisionMatch(file, digest, a.Version):
			r.revised = true
			r.good("VER02", "运行版本 "+label+" 与受支持的官方服务文件一致。")
		case digest == msi1066Service:
			r.fail("VER02", "运行版本 "+label+" 与已核实的官方文件构建不一致。请等原版更新结束后再检查。", errRuntimeStamp)
		case patch:
			r.fail("VER02", "运行版本 "+label+" 带额外修订号。尚未核实此构建，请保留原版，无需重新登录。", errRuntimeStamp)
		case !migrationcheck.NativeVersionFor("windows", a.Version) || !release.CanPreserveWindows(base):
			r.fail("VER02", "运行版本 "+label+" 未通过已验证的原版版本检查。", errRuntimeStamp)
		case file != base:
			r.fail("VER02", "运行版本 "+label+" 与原版程序文件版本不一致。", errRuntimeStamp)
		default:
			r.good("VER02", "运行版本 "+label+" 与原版文件匹配。")
		}
		issues := migrationcheck.CheckStatus(a, now) | migrationcheck.CheckStatus(b, now)
		r.condition("VPN01", issues&migrationcheck.Backend == 0, "原版连接状态为运行中。", "原版连接未就绪，请查看原版的连接状态。")
		r.condition("VPN02", issues&migrationcheck.Tunnel == 0, "已启用系统隧道。", "原版未报告系统隧道。")
		r.condition("ID01", issues&(migrationcheck.Node|migrationcheck.Network|migrationcheck.Map) == 0, "节点、所属网络和网络映射均可核实。", "节点标识、所属网络或网络映射缺失。")
		if a.Self != nil && b.Self != nil {
			r.condition("ID02", issues&migrationcheck.Expired == 0, "未发现节点密钥过期。", "本机状态显示节点密钥已过期。")
		}
		r.condition("ID03", samePeer(a, b) && a.Self != nil && (a.Self.HostName != "" || a.Self.DNSName != ""), "两次读取的节点、设备名称、账号和标签一致。", "节点或设备信息缺失，或两次读取的身份信息不一致。")
		if a.CurrentTailnet != nil && b.CurrentTailnet != nil {
			r.condition("POL01", a.CurrentTailnet.MagicDNSEnabled == b.CurrentTailnet.MagicDNSEnabled, "两次读取的网络 DNS 设置一致。", "读取期间网络 DNS 设置发生变化。")
		}
	}
	if !haveAdapter {
		r.fail("NET01", "没有找到已启用且可查询的 Tailscale 网卡。地址匹配未完成。", errAdapter)
	} else {
		r.good("NET01", "系统 Tailscale 网卡已启用，地址可读取。")
	}
	if haveState && haveAdapter {
		bad := migrationcheck.CheckAddresses(a.TailscaleIPs, first.kernel) | migrationcheck.CheckAddresses(b.TailscaleIPs, second.kernel)
		aa, ok1 := windowsAddresses(a.TailscaleIPs)
		bb, ok2 := windowsAddresses(b.TailscaleIPs)
		r.condition("NET02", ok1 && ok2 && slices.Equal(aa, bb) && bad&(migrationcheck.InvalidAddress|migrationcheck.NoAddress) == 0, "分配地址合法，两次读取一致。", "分配地址为空、格式异常、重复或发生变化。")
		for _, family := range []struct {
			v4          bool
			mask        migrationcheck.Issues
			code, label string
		}{
			{true, migrationcheck.MissingIPv4, "NET03", "IPv4"}, {false, migrationcheck.MissingIPv6, "NET04", "IPv6"},
		} {
			inFamily := func(ip netip.Addr) bool { return ip.IsValid() && ip.Is4() == family.v4 }
			if slices.ContainsFunc(aa, inFamily) || slices.ContainsFunc(bb, inFamily) {
				r.condition(family.code, bad&family.mask == 0, family.label+" 分配地址已在网卡上找到。", family.label+" 分配地址与网卡不匹配。")
			} else {
				r.note(family.code, "未观察到分配的 "+family.label+" 地址。")
			}
		}
	}
	if !havePrefs {
		r.fail("API02", "原版偏好读取不完整。无人值守和网络角色未核实。", windowsfull.ErrUnattendedQuery)
		return
	}
	r.good("API02", "已读取两次本机偏好。")
	issues := migrationcheck.CheckPreferences(p) | migrationcheck.CheckPreferences(q)
	r.login(issues, p.ForceDaemon && q.ForceDaemon)
	r.condition("POL02", issues&migrationcheck.Control == 0, "控制服务属于受支持的范围。", "原版使用了当前迁移工具未支持的控制服务。")
	r.condition("POL03", samePolicy(p, q), "两次读取的 DNS、路由、入站和无人值守设置一致。", "读取期间 DNS、路由、入站或无人值守设置发生变化。")
	r.condition("POL04", !p.RunSSH && !q.RunSSH, "未启用 Tailscale SSH 服务。", "当前迁移工具不支持启用了 SSH 的原版。")
	if issues&migrationcheck.RoleIssues == 0 {
		r.good("ROLE", "未发现不支持的网络角色或额外服务。")
	} else {
		for _, item := range []struct {
			mask       migrationcheck.Issues
			code, name string
		}{
			{migrationcheck.Exit, "ROLE01", "出口节点选择"}, {migrationcheck.ExitLAN, "ROLE02", "出口节点局域网访问"},
			{migrationcheck.Operator, "ROLE03", "委托操作用户"}, {migrationcheck.Web, "ROLE04", "Web 管理"},
			{migrationcheck.Remote, "ROLE05", "远程配置"}, {migrationcheck.Filter, "ROLE06", "自定义包过滤或源地址转换"},
			{migrationcheck.AppConnector, "ROLE07", "应用连接器"}, {migrationcheck.Relay, "ROLE08", "中继服务"},
			{migrationcheck.Tags, "ROLE09", "发布标签"}, {migrationcheck.Routes, "ROLE10", "发布路由"},
			{migrationcheck.Services, "ROLE11", "发布服务"}, {migrationcheck.Shares, "ROLE12", "文件共享"},
		} {
			if issues&item.mask != 0 {
				r.fail(item.code, "当前迁移工具未支持此配置 · "+item.name+"。", errLiveCheck)
			}
		}
	}
}

func (r *diagnosticLog) login(issues migrationcheck.Issues, unattended bool) {
	if issues&migrationcheck.Login != 0 {
		r.fail("VPN03", "未能确认原版已经登录且处于启用状态。", windowsfull.ErrStateProfile)
	} else {
		r.good("VPN03", "原版已登录且处于启用状态。")
	}
	if !unattended {
		r.fail("VPN04", windowsfull.StateGuidance(windowsfull.ErrUnattendedOff), windowsfull.ErrUnattendedOff)
	} else {
		r.good("VPN04", "已开启无人值守。")
	}
}

// The service process is checked on both sides of the reads. Retain no raw
// status, settings, addresses or store bytes in the resulting log.
func (r *diagnosticLog) original(ctx context.Context, p windowsfull.TrialPaths, i inspection) {
	var lock windowsfull.TrialLock
	defer func() {
		if lock.Close() != nil {
			r.fail("FILE04", "原版文件检查未能正常结束。", errLiveCheck)
		}
	}()
	if lock.PinOriginal(ctx, p) != nil {
		r.fail("FILE02", "无法锁定原版文件进行只读核验。", windowsfull.ErrUnattendedQuery)
		return
	}
	version, digest, err := p.VerifyOriginal(ctx)
	if err != nil || version != i.stock.FileVersion {
		r.fail("FILE02", "不能确认原版签名和文件版本保持一致。", errChanged)
		return
	}
	r.good("FILE02", "已核实原版程序签名和文件版本。")
	owner, err := p.RunningOriginal(ctx)
	if err != nil {
		r.fail("SVC02", "无法确认服务进程归属，未连接本机接口。", windowsfull.ErrUnattendedQuery)
	} else {
		rt := trialapi.Transport(owner, windowsfull.ErrUnattendedQuery)
		defer rt.CloseIdleConnections()
		first := sampleOriginal(ctx, rt, readAdapter)
		second := sampleOriginal(ctx, rt, readAdapter)
		if current, e := p.RunningOriginal(ctx); e != nil || current != owner {
			r.fail("SVC02", "检查期间原版服务实例发生变化，已丢弃本轮读数。", errChanged)
		} else {
			r.good("SVC02", "两次核验的原版服务进程一致。")
			r.measuredLive(first, second, version, digest, time.Now())
			r.explainRevision(version, digest, first, second)
		}
	}
	if ctx.Err() != nil {
		return
	}
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		r.fail("FILE03", "无法核实状态访问权限。", windowsfull.ErrStatePermissions)
		return
	}
	data, err := p.ReadPreservedState(ctx, admin)
	clear(data)
	if err != nil {
		r.fail("FILE03", windowsfull.StateGuidance(err), err)
		return
	}
	r.good("FILE03", "原版状态的访问权限、外层格式及保护策略检查通过。")
}
