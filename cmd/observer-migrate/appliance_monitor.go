package main

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/guardtcp"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Root owns only the activation decision. The secret and queue remain in
// the unprivileged writer's private namespace. Never read them here.
type bbBinding struct {
	Run, Target, Collector string
	UID, GID               uint32
	Enabled                bool
	SocketPin              string `json:",omitempty"`
}

func (b bbBinding) valid(id string) bool {
	return b.Run == id && runID.MatchString(id) && digest.MatchString(b.Target) &&
		(b.SocketPin == "" || digest.MatchString(b.SocketPin)) &&
		ingest.FullCollector(b.Collector) && b.UID > 0 && b.UID < 65534 && b.GID > 0 && b.GID < 65534
}

// Bind the private route at the attended join. Do not infer a route from
// an old writer record, or let the child supply a fresh destination later.
func bbSocketPin(addresses []netip.Addr, expected, server string) (string, error) {
	dst, err := netip.ParseAddr(server)
	if err != nil || dst.String() != server {
		return "", errBBWriter
	}
	var src netip.Addr
	var local []netip.Addr
	for _, ip := range addresses {
		if !protocol.IsTailnetIP(ip) {
			continue
		}
		local = append(local, ip)
		if ip.BitLen() == dst.BitLen() {
			if src.IsValid() {
				return "", errBBWriter
			}
			src = ip
		}
	}
	actual, err := addressSet(local)
	// A fresh login has no saved stock address set. Its current Full
	// identity and own addresses are verified again by the child.
	if err != nil || expected != "" && actual != expected {
		return "", errBBWriter
	}
	pin, err := guardtcp.Pin(src, dst)
	if err != nil {
		return "", errBBWriter
	}
	return pin, nil
}

func bbDecodeBinding(data []byte, id string) (bbBinding, error) {
	var b bbBinding
	if len(data) > 1024 || json.Unmarshal(data, &b) != nil || !b.valid(id) {
		return bbBinding{}, errBBWriter
	}
	raw, err := json.Marshal(b)
	if err != nil || !bytes.Equal(raw, data) {
		return bbBinding{}, errBBWriter
	}
	return b, nil
}

func bbJoinResult(data []byte) (string, string, error) {
	first, _, _ := bytes.Cut(data, []byte{'\n'})
	fields := strings.Split(string(first), " ")
	if len(fields) != 3 || fields[0] != "Collector" || !ingest.FullCollector(fields[1]) ||
		fields[2] != "active" && fields[2] != "pending" {
		return "", "", errBBWriter
	}
	return fields[1], fields[2], nil
}

type bbReceipt struct {
	// Only the owning pipe reader touches the bounded line buffer.
	line    [192]byte
	n       int
	drop    bool
	at      atomic.Int64
	pending atomic.Bool
}

func (r *bbReceipt) Write(p []byte) (int, error) {
	for _, v := range p {
		switch {
		case v == '\n':
			if !r.drop {
				switch string(r.line[:r.n]) {
				case "Full snapshot acknowledged":
					r.at.Store(time.Now().Unix())
					r.pending.Store(false)
				default:
					if bytes.HasPrefix(r.line[:r.n], []byte("Waiting for approval of collector ")) {
						r.pending.Store(true)
					}
				}
			}
			clear(r.line[:r.n])
			r.n, r.drop = 0, false
		case r.n == len(r.line):
			r.drop = true
		default:
			r.line[r.n] = v
			r.n++
		}
	}
	return len(p), nil
}

func bbReceiptState(r *bbReceipt) string {
	if r == nil {
		return "starting"
	}
	if r.pending.Load() {
		return "pending"
	}
	if r.at.Load() == 0 {
		return "awaiting-receipt"
	}
	return "acknowledged"
}

// A stale, incomplete or contradictory row must never serve as a receipt
// for a new invocation, even if the writer is currently running.
func bbReceiptReport(raw []byte, run, instance string, now time.Time) (string, string) {
	const unknown = "unconfirmed"
	line, complete := strings.CutSuffix(string(raw), "\n")
	f := strings.Split(line, " ")
	if !complete || len(f) != 4 || f[0] != run || f[1] != instance ||
		!runID.MatchString(run) || !runID.MatchString(instance) {
		return "running", unknown
	}
	switch f[2] {
	case "pending", "awaiting-receipt":
		if f[3] == "0" {
			return f[2], unknown
		}
	case "acknowledged":
		at, e := strconv.ParseInt(f[3], 10, 64)
		if e == nil && at > 0 && at <= now.Unix() && strconv.FormatInt(at, 10) == f[3] {
			return f[2], time.Unix(at, 0).UTC().Format(time.RFC3339)
		}
	}
	return "running", unknown
}
