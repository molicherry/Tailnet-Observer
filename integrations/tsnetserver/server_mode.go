package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

type serverMode string

const (
	modeAuto       serverMode = "auto"
	modeHost       serverMode = "host"
	modeStandalone serverMode = "standalone"
)

var (
	errMode        = errors.New("invalid server mode or selection state, check server-mode DIR status")
	errHost        = errors.New("cannot verify the host Tailscale service, control, kernel interface or node identity")
	errHostListen  = errors.New("cannot bind the verified Tailscale interface and address on TCP 8080, check port availability and kernel support")
	errModeProfile = errors.New("mode not ready, pair it first with server-init DIR --mode host or --mode standalone")
	errHostOrigins = errors.New("host mode does not support --origins")
)

func parseServerOptions(args []string) (serverMode, fieldOptions, error) {
	m := modeAuto
	if len(args) > 0 && args[0] == "--mode" {
		if len(args) < 2 {
			return "", fieldOptions{}, errMode
		}
		m = serverMode(args[1])
		if m != modeAuto && !m.explicit() {
			return "", fieldOptions{}, errMode
		}
		args = args[2:]
	}
	keyPrompt := m == modeStandalone && len(args) > 0 && args[0] == "--auth-key"
	if keyPrompt {
		args = args[1:]
	}
	opts, err := parseFieldOptions(args)
	opts.keyPrompt = keyPrompt
	return m, opts, err
}

func (m serverMode) explicit() bool { return m == modeHost || m == modeStandalone }

// Keep the original standalone layout. No copies, moves or shared stores.
func (m serverMode) dir(root string) string {
	if m == modeHost {
		return filepath.Join(root, "host")
	}
	return root
}

// Active is the last committed choice. A request is consumed before starting
// its target. Even a process crash then leaves only the previous mode selected.
type modeSelection struct {
	active  serverMode
	pending serverMode
	failed  serverMode
}

func (s modeSelection) valid() bool {
	if !s.active.explicit() {
		return false
	}
	if s.pending != "" {
		return s.pending.explicit() && s.pending != s.active && s.failed == ""
	}
	return s.failed == "" || s.failed.explicit() && s.failed != s.active
}

func (s modeSelection) encode() string {
	return "v1 " + string(s.active) + " " + string(s.pending) + " " + string(s.failed) + "\n"
}

// With no completed pairing the legacy-compatible standalone default is
// internal only. Reporting a selected node here would mislead a fresh install.
func (s modeSelection) status(host, standalone string) string {
	label := func(m serverMode) string {
		if m == "" {
			return "none"
		}
		return string(m)
	}
	selected := label(s.active)
	if host == "not-paired" && standalone == "not-paired" && s.pending == "" && s.failed == "" {
		selected = "none"
	}
	return fmt.Sprintf("selected=%s pending=%s failed=%s host=%s standalone=%s", selected, label(s.pending), label(s.failed), host, standalone)
}

func decodeSelection(data string) (modeSelection, error) {
	parts := strings.Split(strings.TrimSuffix(data, "\n"), " ")
	if len(parts) == 4 {
		s := modeSelection{serverMode(parts[1]), serverMode(parts[2]), serverMode(parts[3])}
		if s.valid() && s.encode() == data {
			return s, nil
		}
	}
	return modeSelection{}, errMode
}

func (s modeSelection) request(target serverMode) (modeSelection, error) {
	if !s.valid() || !target.explicit() || s.active == target || s.pending != "" {
		return s, errMode
	}
	return modeSelection{active: s.active, pending: target}, nil
}

type modeStarter func(mode serverMode, ready func() error) error

// Release the selector lock only when storage, listener and identity are ready.
// A runtime error (after ready) never triggers a different network identity.
func startSelected(ctx context.Context, s modeSelection, save func(modeSelection) error, release func() error, start modeStarter, reportFailure func(serverMode)) error {
	if !s.valid() {
		return errMode
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.pending == "" {
		return start(s.active, release)
	}
	if err := save(modeSelection{active: s.active, failed: s.pending}); err != nil {
		return err
	}
	committed := false
	attempt := start(s.pending, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// A failed directory sync may mean the rename is already visible.
		// Do not run either service under an ambiguous selector.
		committed = true
		if err := save(modeSelection{active: s.pending}); err != nil {
			return err
		}
		return release()
	})
	if committed || ctx.Err() != nil {
		return attempt
	}
	if attempt == nil {
		return errMode
	}
	reportFailure(s.pending)
	if err := start(s.active, release); err != nil {
		return errors.Join(attempt, err)
	}
	return nil
}
