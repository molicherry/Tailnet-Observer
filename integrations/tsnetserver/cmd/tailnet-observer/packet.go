package main

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/relayprobe"
	"github.com/molicherry/Tailnet-Observer/internal/linkcheck"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func parsePacket(args []string) (action, error) {
	if (len(args) != 3 && len(args) != 4) || args[0] != "diagnose" || args[1] != "--confirm" {
		return action{}, errInput
	}
	a := action{name: "diagnose", value: args[len(args)-1]}
	if len(args) == 4 {
		if args[2] != "--system-dns" {
			return action{}, errInput
		}
		a.name = "diagnose-dns"
	}
	if ip, ok := tailIP(a.value); !ok || !relayprobe.CandidateIP(ip) || ip.String() != a.value {
		return action{}, errInput
	}
	return a, nil
}

func familyCheck(s string) string {
	switch s {
	case linkcheck.Exact:
		return "与设备地址一致"
	case linkcheck.Different:
		return "与设备地址不同"
	case linkcheck.Mixed:
		return "含多类地址"
	case linkcheck.Fake:
		return "仅返回 FakeIP 范围地址"
	default:
		return "无该地址族结果"
	}
}

func showPacket(out io.Writer, r linkcheck.Report) error {
	if !r.Valid(r.DNS.Status != linkcheck.NotChecked) {
		return errInput
	}
	if r.Status != linkcheck.Complete {
		_, e := fmt.Fprintln(out, surveyLabel(r.Status))
		return e
	}
	var b strings.Builder
	const layout = "2006-01-02 15:04:05.000"
	fmt.Fprintf(&b, "本机至所选设备 · %s  %s 至 %s UTC\n", r.Method, time.UnixMilli(r.Started).UTC().Format(layout), time.UnixMilli(r.Ended).UTC().Format(layout))
	fmt.Fprintln(&b, "隧道内 IPv4 回显，已设置 DF，大小含 IPv4 与 ICMP 头。耗时含本机处理。")
	for _, e := range r.Echoes {
		v := "等待回显超时"
		if e.Outcome == linkcheck.Reply {
			v = "收到回显 · " + (time.Duration(e.RTTUS) * time.Microsecond).String()
		}
		if e.Outcome == linkcheck.PacketTooBig {
			v = "系统报告包过大，未计为超时"
		}
		fmt.Fprintf(&b, "  %4d 字节    %s\n", e.Bytes, v)
	}
	paths := map[protocol.PathType]string{protocol.PathTypeDirectIPv4: "IPv4 直连", protocol.PathTypeDirectIPv6: "IPv6 直连", protocol.PathTypePeerRelay: "对端中继", protocol.PathTypeDERP: "DERP 中继"}
	if p := paths[r.Path]; p != "" {
		fmt.Fprintln(&b, "测试期间核心选择保持为"+p+"，无法据此确定每个包的实际路径。")
	} else {
		fmt.Fprintln(&b, "测试期间路径发生变化或缺少连续记录，无法按同一路径比较包大小。")
	}
	switch r.DNS.Status {
	case linkcheck.Resolved:
		fmt.Fprintf(&b, "系统解析器 · 该设备的 MagicDNS 名称\n  IPv4    %s\n  IPv6    %s\n", familyCheck(r.DNS.IPv4), familyCheck(r.DNS.IPv6))
	case linkcheck.NoAnswer:
		fmt.Fprintln(&b, "系统解析器未返回可核验的地址。")
	case linkcheck.Skipped:
		fmt.Fprintln(&b, "缺少可验证的 MagicDNS 名称或解析条件，已跳过域名比对。")
	default:
		fmt.Fprintln(&b, "未选择系统 DNS 检查。")
	}
	size, dns := r.Clues()
	if size {
		fmt.Fprintln(&b, "R13 · 低置信度 · 两次小包成功，大包超时。建议核查隧道分片、路径 MTU 和代理链路，一次超时也可能来自限速或偶发丢包。")
	}
	if dns {
		fmt.Fprintln(&b, "R14 · 低置信度 · IP 回显成功，名称只返回不匹配的 IPv4 FakeIP，未见匹配的 IPv6。建议核查本机 DNS 接管顺序和域名例外。")
	}
	fmt.Fprintln(&b, "本次未测物理 MTU、外层分片、浏览器解析或业务请求。未改变网络设置。")
	n, e := io.WriteString(out, b.String())
	if e == nil && n != b.Len() {
		return io.ErrShortWrite
	}
	return e
}
