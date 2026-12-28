package main

import (
	"bytes"
	"errors"
	"testing"
	"time"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"golang.org/x/sys/windows"
)

func TestPacketWindowsEchoFlagsAndStatus(t *testing.T) {
	opts := echoPolicy(true)
	if echoPolicy(false) != nil || opts == nil || *opts != (echoOptions{ttl: 64, flags: 2}) {
		t.Fatal("DF flags")
	}
	dst := [4]byte{100, 64, 20, 12}
	var buf [192]uint64
	for _, c := range []struct {
		count  uintptr
		status uint32
		df     bool
		want   error
	}{
		{0, 11009, true, errInnerSize}, {1, 11009, true, errInnerSize}, {0, 11009, false, errPinnedRoute},
		{0, 11010, true, lite.ErrEchoTimeout}, {0, 11010, false, lite.ErrEchoTimeout},
		{0, 5, true, errPinnedRoute}, {1, 11003, true, errPinnedRoute}, {2, 11009, true, errPinnedRoute},
	} {
		buf[0] = uint64(c.status) << 32
		if _, err := classifyReply(dst, c.count, windows.Errno(c.status), &buf, nil, c.df, time.Millisecond); !errors.Is(err, c.want) {
			t.Fatal(c, err)
		}
	}
	for _, size := range []int{16, 1200} {
		data := bytes.Repeat([]byte{0xc5}, size)
		buf = [192]uint64{uint64(echoIPv4(dst)), uint64(size) << 32}
		raw := unsafe.Slice((*byte)(unsafe.Pointer(&buf[0])), int(unsafe.Sizeof(buf)))
		copy(raw[40:], data)
		if dur, e := classifyReply(dst, 1, nil, &buf, data, true, time.Millisecond); e != nil || dur != time.Millisecond {
			t.Fatal("missing matching echo")
		}
		raw[40]++
		if _, e := classifyReply(dst, 1, nil, &buf, data, true, time.Millisecond); e == nil {
			t.Fatal("changed echo data")
		}
		raw[40]--
		buf[0]++
		if _, e := classifyReply(dst, 1, nil, &buf, data, true, time.Millisecond); e == nil {
			t.Fatal("wrong address")
		}
	}
}
