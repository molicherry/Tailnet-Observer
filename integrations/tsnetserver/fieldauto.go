package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"tailscale.com/client/local"
)

// Only the operator's local companion sees the SSH terminal. Its child pipes
// are private to this process. Never print raw frames, child errors or URLs.
type fieldBridge struct {
	input  io.Writer
	events *bufio.Scanner
}

func newFieldBridge(input io.Writer, events io.Reader) fieldBridge {
	s := bufio.NewScanner(events)
	s.Buffer(make([]byte, 2048), 2048)
	return fieldBridge{input: input, events: s}
}

func (b fieldBridge) send(line string) error {
	if _, err := fmt.Fprintln(b.input, line); err != nil {
		return errors.New("private session input failed")
	}
	return nil
}

func (b fieldBridge) next() (string, error) {
	if !b.events.Scan() {
		return "", errors.New("private session closed or sent an invalid frame")
	}
	line := b.events.Text()
	switch line {
	case "FAIL denied":
		return "", errors.New("Talus terminal permission denied; check servers:terminal and target scope")
	case "FAIL target":
		return "", errors.New("Talus server identity, host trust or local SSH permission check failed")
	case "FAIL preflight":
		return "", errors.New("remote file, checksum, ownership or execution check failed")
	case "FAIL timeout":
		return "", errors.New("private session timed out")
	case "FAIL protocol":
		return "", errors.New("unexpected remote output or missing receipt")
	}
	if strings.HasPrefix(line, "FAIL") {
		return "", errors.New("Talus terminal connection failed")
	}
	return line, nil
}

func (b fieldBridge) pair(src liveNode, domain string, approve func(string) error) (fieldPair, error) {
	return b.pairWith(testPairing, src, domain, approve)
}

func (b fieldBridge) pairWith(mode pairProtocol, src liveNode, domain string, approve func(string) error) (fieldPair, error) {
	const empty = "unexpected private session response"
	ready, err := b.next()
	if err != nil {
		return fieldPair{}, err
	}
	if ready != "READY" {
		return fieldPair{}, errors.New(empty)
	}
	request, finish, err := mode.start(src, domain)
	if err != nil {
		return fieldPair{}, errors.New("cannot start private pairing")
	}
	if err := b.send(request); err != nil {
		return fieldPair{}, err
	}
	response, err := b.next()
	if err != nil {
		if domain != "" {
			return fieldPair{}, errors.Join(err, errors.New("before approval, verify the Linux account and run field-cert-check locally on Linux"))
		}
		return fieldPair{}, err
	}
	// Only server-init may resume a previously approved, still unpaired node.
	if link, ok := strings.CutPrefix(response, "LOGIN "); ok || mode != servicePairing {
		if !ok || !approvalURL.MatchString(link) {
			return fieldPair{}, errors.New("refused unexpected Tailscale login destination")
		}
		if approve(link) != nil {
			return fieldPair{}, errors.New("cannot open the private approval page")
		}
		response, err = b.next()
		if err != nil {
			return fieldPair{}, err
		}
	}
	if mode == servicePairing {
		line, ok := strings.CutPrefix(response, "PAIR ")
		if !ok {
			return fieldPair{}, errors.New(empty)
		}
		return finishServicePair(line, finish)
	}
	fields := strings.Split(response, " ")
	if len(fields) != 3 || fields[0] != "PAIR" || !strings.HasPrefix(fields[1], linuxPrefix) {
		return fieldPair{}, errors.New(empty)
	}
	p, err := finish(fields[1])
	if err != nil || p.fingerprint != fields[2] {
		return fieldPair{}, errors.New("Linux pairing or fingerprint check failed")
	}
	return p, nil
}

func (b fieldBridge) restart(ctx context.Context, code string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := b.send("restart"); err != nil {
		return err
	}
	reply, err := b.next()
	if err != nil {
		return err
	}
	if len(code) != 8 || reply != "RESTARTED "+code {
		return errors.New("Linux restart receipt mismatch")
	}
	return ctx.Err()
}

func (b fieldBridge) finish() error {
	if err := b.send("quit"); err != nil {
		return err
	}
	last, err := b.next()
	if err != nil || last != "DONE" || b.events.Scan() || b.events.Err() != nil {
		return errors.New("temporary node logout, database cleanup or remote exit unconfirmed")
	}
	return nil
}

var (
	fieldHostFile = regexp.MustCompile("^/tmp/observer-check-linux-(amd64|arm64)-[0-9a-f]{12}$")
	fieldHostSHA  = regexp.MustCompile("^[0-9a-f]{64}$")
)

func validAutoTarget(args []string) bool {
	if len(args) != 4 || !fieldHostFile.MatchString(args[2]) ||
		!fieldHostSHA.MatchString(args[3]) || !strings.HasSuffix(args[2], "-"+args[3][:12]) {
		return false
	}
	return validTalusServer(args[0], args[1])
}

func validTalusServer(id, name string) bool {
	n, err := strconv.ParseUint(id, 10, 53)
	return err == nil && n > 0 && id == strconv.FormatUint(n, 10) &&
		len(name) > 0 && len(name) <= 256 && !strings.ContainsAny(name, "\x00\r\n")
}

func autoField(parent context.Context, args []string) error {
	if len(args) < 5 || !validAutoTarget(args[1:5]) {
		return errors.New("usage: field-auto PLUGIN_DIR SERVER_ID NAME /tmp/observer-check-linux-ARCH-SHA_PREFIX SHA256 [--https DOMAIN [--ipv6]]")
	}
	opts, err := parseFieldOptions(args[5:])
	if err != nil {
		return err
	}
	fmt.Println(opts.summary())
	if runtime.GOOS != "windows" || !localRoot(args[0]) {
		return errors.New("field-auto needs Windows and a trusted absolute local Talus Connect directory")
	}
	if err := checkEnvironment(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Minute)
	defer cancel()
	client := new(local.Client)
	src, err := installedNode(ctx, client, opts.ipv6)
	if err != nil {
		return err
	}
	// Domain and address family travel only in the authenticated pairing
	// transcript. The SSH adapter still receives exactly four arguments.
	err = runTalusAdapter(ctx, args[0], "field-terminal.mjs", args[1:5], func(b fieldBridge) error {
		fmt.Println("Windows client verified. Checking the remote test program and SSH terminal.")
		pair, err := b.pair(src, opts.domain, approveObserver)
		if err != nil {
			return err
		}
		restart := func(c context.Context, proof string) error {
			fmt.Println("Registration, ACK, readback, authorization and replay passed. Reopening the private service.")
			return b.restart(c, proof)
		}
		if err := runPairedField(ctx, client, src, pair, os.Stdout, restart); err != nil {
			return err
		}
		fmt.Println("New connection, persisted snapshot and replay verified. Checking cleanup.")
		return b.finish()
	})
	if err != nil {
		return err
	}
	fmt.Println("Temporary node logout, database cleanup and remote exit confirmed.\nPASS")
	return nil
}

func approveObserver(link string) error {
	if err := openApproval(link); err != nil {
		return err
	}
	fmt.Println("Approve observer-server in the Tailscale browser window. No codes are needed.")
	return nil
}

func runTalusAdapter(parent context.Context, dir, script string, args []string, exchange func(fieldBridge) error) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	bridge := filepath.Join(dir, "server", script)
	if info, e := os.Lstat(bridge); e != nil || !info.Mode().IsRegular() {
		return errors.New("Talus Connect adapter missing; verify the installed plugin directory")
	}
	cmd := exec.CommandContext(ctx, "node", append([]string{bridge}, args...)...)
	cmd.WaitDelay = 3 * time.Second
	cmd.Dir = dir
	in, err := cmd.StdinPipe()
	if err != nil {
		return errors.New("cannot create private input")
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		if in.Close() != nil {
			return errors.New("cannot close private input")
		}
		return errors.New("cannot create private output")
	}
	if err := cmd.Start(); err != nil {
		return errors.New("cannot launch the local Talus Connect adapter; check Node.js")
	}
	result := exchange(newFieldBridge(in, out))
	// EOF asks the companion to close SSH on a failed exchange.
	if closeErr := in.Close(); closeErr != nil && result == nil {
		result = errors.New("private channel close failed")
	}
	stop := time.AfterFunc(10*time.Second, cancel)
	waitErr := cmd.Wait()
	stop.Stop()
	if result != nil {
		return result
	}
	if waitErr != nil || ctx.Err() != nil {
		return errors.New("Talus adapter did not exit cleanly")
	}
	return nil
}
