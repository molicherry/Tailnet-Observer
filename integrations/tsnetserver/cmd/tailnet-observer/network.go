package main

import (
	"fmt"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
)

func networkText(n *full.CachedNetwork, now time.Time) string {
	if !n.ValidAt(now) {
		return ""
	}
	family := func(result string, regions int) string {
		switch result {
		case "reply":
			return fmt.Sprintf("收到回应（%d 个区域）", regions)
		case "no-reply":
			return "本次未见回应"
		default:
			return "缺少证据"
		}
	}
	mapping := map[string]string{"varies": "随目标变化", "unchanged": "本次未见变化", "unknown": "缺少证据"}
	discovery := map[string]string{"detected": "发现", "unseen": "本次未发现", "unknown": "未知"}
	return fmt.Sprintf("核心已有检查 %s · 只读，未发起新探测\nUDP / STUN · IPv4 %s · IPv6 %s\nIPv4 映射 · %s\nUPnP %s · NAT-PMP %s · PCP %s\n仅代表检查时的底层环境。不能据此判定 UDP 被封锁、NAT 类型或映射已建立。",
		n.At.Local().Format("2006-01-02 15:04:05 -07:00"), family(n.UDP4, n.Regions4), family(n.UDP6, n.Regions6),
		mapping[n.Mapping], discovery[n.UPnP], discovery[n.PMP], discovery[n.PCP])
}
