//go:build android

package androidfull

import (
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"sync/atomic"

	"golang.org/x/sys/unix"
	"tailscale.com/net/netmon"
	"tailscale.com/net/netns"
)

// Android restricts interface enumeration for unprivileged processes. Use
// the non-VPN default LinkProperties supplied by ConnectivityManager. No
// application traffic, SSIDs or process list are queried. Base resolvers
// are consumed locally by the core only, never attached to diagnostics.
type link struct {
	Name       string
	MTU, Index int
	Addresses  []string
	DNS        []string
}

var activeLink atomic.Pointer[link]

func Configure(protect func(int) bool) {
	netns.SetAndroidProtectFunc(func(fd int) error {
		if !protect(fd) {
			return errUnavailable
		}
		return nil
	})
	netmon.RegisterInterfaceGetter(func() ([]netmon.Interface, error) {
		l := activeLink.Load()
		if l == nil {
			return nil, nil
		}
		a := netmon.Interface{Interface: &net.Interface{Name: l.Name, Index: l.Index, Flags: net.FlagUp | net.FlagRunning | net.FlagMulticast, MTU: l.MTU}, AltAddrs: []net.Addr{}}
		for _, value := range l.Addresses {
			ip, n, err := net.ParseCIDR(value)
			if err == nil {
				n.IP = ip
				a.AltAddrs = append(a.AltAddrs, n)
			}
		}
		return []netmon.Interface{a}, nil
	})
}

func UpdateLink(data []byte) bool {
	baseDNS.Store(nil)
	var l link
	if len(data) > 8192 || json.Unmarshal(data, &l) != nil || l.Index <= 0 || l.Name == "" || len(l.Name) > 64 || len(l.Addresses) > 64 {
		activeLink.Store(nil)
		netmon.UpdateLastKnownDefaultRouteInterface("")
		return false
	}
	if l.MTU <= 0 {
		l.MTU = 1500
	}
	var usable bool
	for _, value := range l.Addresses {
		if p, err := netip.ParsePrefix(value); err == nil && p.Addr().IsGlobalUnicast() {
			usable = true
			break
		}
	}
	if !usable {
		activeLink.Store(nil)
		netmon.UpdateLastKnownDefaultRouteInterface("")
		return false
	}
	if len(l.DNS) <= 8 {
		var resolvers []netip.Addr
		for _, value := range l.DNS {
			ip, err := netip.ParseAddr(value)
			if err == nil && validBaseDNS(ip) {
				resolvers = append(resolvers, ip)
			}
		}
		baseDNS.Store(&resolvers)
	}
	activeLink.Store(&l)
	netmon.UpdateLastKnownDefaultRouteInterface(l.Name)
	return true
}

func AcceptFD(fd int) *os.File {
	if fd < 0 {
		return nil
	}
	unix.CloseOnExec(fd)
	if unix.SetNonblock(fd, true) != nil {
		if unix.Close(fd) != nil {
			return nil
		}
		return nil
	}
	// A nonblocking descriptor is registered with Go's runtime poller so a
	// close wakes a pending Read when Android revokes or replaces the VPN.
	return os.NewFile(uintptr(fd), "ObserverTUN")
}
