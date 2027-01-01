package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type initPlan struct {
	base  string
	mode  serverMode
	first bool
}

func (p initPlan) dir() string { return p.mode.dir(p.base) }

func planInit(root string, requested serverMode, detect func() (serverMode, error)) (initPlan, error) {
	s, err := readServerSelection(root)
	if err != nil {
		return initPlan{}, err
	}
	if s.pending != "" {
		return initPlan{}, errModeBusy
	}
	active, err := hasProfile(root, s.active)
	if err != nil {
		return initPlan{}, err
	}
	m := requested
	if active {
		if !m.explicit() || s.active == m {
			return initPlan{}, errWriteProfile
		}
	} else {
		// Unfinished dedicated enrollment must be resumed as standalone, never
		// reinterpreted as a fresh host setup when tailscaled appears later.
		other := modeHost
		if s.active == modeHost {
			other = modeStandalone
		}
		found, err := hasProfile(root, other)
		if err != nil || found {
			return initPlan{}, errMode
		}
		pinned := false
		for _, name := range []string{modeFile, "tsnet", "enrolled-node"} {
			if _, err := os.Lstat(filepath.Join(root, name)); err == nil {
				pinned = true
			} else if !os.IsNotExist(err) {
				return initPlan{}, errProfile
			}
		}
		if pinned {
			if requested != modeAuto && requested != s.active {
				return initPlan{}, errMode
			}
			m = s.active
		} else if m == modeAuto {
			m, err = detect()
			if err != nil {
				return initPlan{}, err
			}
		}
	}
	if !m.explicit() {
		return initPlan{}, errMode
	}
	present, err := hasProfile(root, m)
	if err != nil {
		return initPlan{}, err
	}
	if present {
		return initPlan{}, errWriteProfile
	}
	if m == modeHost {
		dir := m.dir(root)
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return initPlan{}, errProfile
		}
		if !trustedServiceRoot(dir) {
			return initPlan{}, errProfile
		}
	}
	p := initPlan{root, m, !active}
	if err := checkInitFiles(p.dir()); err != nil {
		return initPlan{}, err
	}
	if !active && m == modeHost {
		if err := checkInitFiles(root); err != nil {
			return initPlan{}, err
		}
	}
	return p, nil
}

func checkInitFiles(dir string) error {
	for _, name := range []string{"config.json", "private.sqlite", "collectors.sqlite", collectorBindingFile, "web.sqlite", "origin-web.sqlite", "relay-usage.sqlite", "alerts.sqlite", "alert-destination"} {
		for _, ext := range []string{"", "-shm", "-wal", "-journal"} {
			if _, e := os.Lstat(filepath.Join(dir, name+ext)); !os.IsNotExist(e) {
				return errWriteProfile
			}
		}
	}
	return nil
}

func (p initPlan) publish(ctx context.Context, cfg settings) (err error) {
	unlock, err := selectorLock(p.base, ".server-mode.lock")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	current, err := readServerSelection(p.base)
	if err != nil {
		return err
	}
	active, err := hasProfile(p.base, current.active)
	if err != nil || current.pending != "" || p.first == active || (!p.first && p.mode == current.active) ||
		((p.mode == modeHost) != (cfg.Host != nil)) {
		return errMode
	}
	if err := checkInitFiles(p.dir()); err != nil {
		return err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return errConfig
	}
	if p.first {
		current = modeSelection{active: p.mode}
	}
	// Publish the selector before the very first host config. A failure in
	// between leaves an unpaired profile, never an implicit identity change.
	if err := writeSelection(ctx, p.base, current); err != nil {
		return err
	}
	if err := publishPrivate(ctx, filepath.Join(p.dir(), "config.json"), raw); err != nil {
		return err
	}
	if err := syncModeDir(p.dir()); err != nil {
		return err
	}
	if p.first {
		fmt.Println("Persistent server paired. Start the service after this command exits.")
	} else {
		fmt.Printf("Prepared %s separately. Use server-mode DIR switch %s and restart Observer when ready.\n", p.mode, p.mode)
	}
	return nil
}

func (p initPlan) pair(ctx context.Context, t fieldConsole, response string, pair fieldPair, pin *hostPairing, checkPeer func() error) error {
	if err := checkPeer(); err != nil {
		return err
	}
	receipt, err := t.prompt(ctx, "Paste this full response line on Windows\n"+response+" "+serviceProof(pair, "server")+
		"\nPaste the Windows save receipt (TOP1OK.)")
	if err != nil {
		return err
	}
	cfg, err := serverGrant(pair, receipt)
	if err != nil {
		return err
	}
	if err := checkPeer(); err != nil {
		return err
	}
	cfg.Host = pin
	return p.publish(ctx, cfg)
}

func (p initPlan) pairHost(ctx context.Context, t fieldConsole, req string, src liveNode, sys hostSystem, preflight func(context.Context, hostSnapshot) error) error {
	first, err := sys.snapshot(ctx, src.ip.Is6())
	if err != nil {
		return err
	}
	dst, pin, err := first.pairedNode(src)
	if err != nil {
		return err
	}
	response, pair, err := servicePairing.accept(req, dst)
	if err != nil {
		return err
	}
	g, err := sys.guard(pair.ns, dst.ip, pin, first.index)
	if err != nil {
		return err
	}
	if err := preflight(ctx, first); err != nil {
		return err
	}
	return p.pair(ctx, t, response, pair, pin, func() error { return g.check(ctx, true) })
}

func probeHostBind(ctx context.Context, s hostSnapshot) error {
	ln, err := listenHost(ctx, s.ip, s.index)
	if err != nil {
		return err
	}
	if ln.Close() != nil {
		return errHostListen
	}
	return nil
}
