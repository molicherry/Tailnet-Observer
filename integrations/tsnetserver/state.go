package main

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"time"

	"tailscale.com/feature/buildfeatures"
	"tailscale.com/ipn"
	"tailscale.com/ipn/store"
	"tailscale.com/tsnet"
	"tailscale.com/types/key"
)

var errState = errors.New("dedicated enrolled tsnet state required")

func discardLog(string, ...any) {}

func checkEnvironment() error {
	if buildfeatures.HasLogTail {
		return errors.New("rebuild with -tags=ts_omit_logtail")
	}
	for _, name := range []string{"TS_AUTHKEY", "TS_AUTH_KEY", "TS_CONTROL_URL", "TS_CLIENT_ID",
		"TS_CLIENT_SECRET", "TS_ID_TOKEN", "TS_AUDIENCE", "TSNET_FORCE_LOGIN"} {
		if os.Getenv(name) != "" {
			return errors.New("remove implicit tsnet authorization and control overrides")
		}
	}
	return nil
}

// Validate and reuse the same file store. tsnet otherwise creates empty
// state and starts an interactive login, even without an explicit auth key.
func existingServer(dir, nodeID string) (*tsnet.Server, error) {
	if err := checkEnvironment(); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "tailscaled.state")
	if !privatePath(dir, true) || !privatePath(path, false) {
		return nil, errState
	}
	st, err := store.NewFileStore(discardLog, path)
	if err != nil {
		return nil, errState
	}
	host, err := enrolledHost(st, nodeID)
	if err != nil {
		return nil, err
	}
	return &tsnet.Server{
		Dir: dir, Store: st, Hostname: host, ControlURL: ipn.DefaultControlURL,
		Logf: discardLog, UserLogf: discardLog,
		SystemDial: (&net.Dialer{Timeout: 20 * time.Second}).DialContext,
	}, nil
}

func enrolledHost(st ipn.StateStore, nodeID string) (string, error) {
	var machine key.MachinePrivate
	data, err := st.ReadState(ipn.MachineKeyStateKey)
	if err != nil || machine.UnmarshalText(data) != nil || machine.IsZero() {
		return "", errState
	}
	// tsnet uses LocalBackendStartKeyOSNeutral, including on Windows.
	current, err := st.ReadState(ipn.CurrentProfileStateKey)
	if err != nil || len(current) == 0 {
		return "", errState
	}
	var profiles map[ipn.ProfileID]ipn.LoginProfile
	data, err = st.ReadState(ipn.KnownProfilesStateKey)
	if err != nil || json.Unmarshal(data, &profiles) != nil || len(profiles) != 1 {
		return "", errState
	}
	for id, p := range profiles {
		if id == "" || id != p.ID || p.Key != ipn.StateKey(current) || p.LocalUserID != "" ||
			string(p.NodeID) != nodeID || (p.ControlURL != "" && p.ControlURL != ipn.DefaultControlURL) {
			return "", errState
		}
		// Up resets persisted Serve state. Refuse to take over a node
		// that already has services configured, even momentarily.
		serve, err := st.ReadState(ipn.ServeConfigKey(id))
		if (err == nil && string(serve) != "{}") || (err != nil && !errors.Is(err, ipn.ErrStateNotExist)) {
			return "", errState
		}
	}
	var prefs ipn.Prefs
	data, err = st.ReadState(ipn.StateKey(current))
	if err != nil || json.Unmarshal(data, &prefs) != nil || prefs.LoggedOut || !prefs.WantRunning ||
		len(prefs.AdvertiseServices) != 0 || len(prefs.AdvertiseRoutes) != 0 ||
		(prefs.ControlURL != "" && prefs.ControlURL != ipn.DefaultControlURL) ||
		prefs.Persist == nil || prefs.Persist.PrivateNodeKey.IsZero() || string(prefs.Persist.NodeID) != nodeID {
		return "", errState
	}
	return prefs.Hostname, nil
}
