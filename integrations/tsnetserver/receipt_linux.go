package main

import (
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Only the system service publishes transient status. Never dial a socket
// supplied by a user or write to the collector's credential directory.
func publishReceipt(root, version string) error {
	const path = "/run/systemd/notify"
	if root != "/var/lib/observer-agent-full" || os.Getenv("NOTIFY_SOCKET") != path {
		return nil
	}
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		return err
	}
	status := "STATUS="
	if version != "" {
		status += fmt.Sprintf("Observer %d %d %s", os.Getpid(), time.Now().Unix(), version)
	}
	return errors.Join(unix.Sendto(fd, []byte(status), unix.MSG_DONTWAIT, &unix.SockaddrUnix{Name: path}), unix.Close(fd))
}
