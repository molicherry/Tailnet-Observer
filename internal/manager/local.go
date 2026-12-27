package manager

import (
	"context"
	"errors"
	"net"
	"os"
	"strconv"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

type dashboardRequest struct {
	Draft *d.Draft `json:"draft,omitempty"`
}
type adminRequest struct {
	Decision *d.Decision `json:"decision,omitempty"`
}

// These two handlers intentionally accept disjoint wire contracts.
func (m *Manager) dashboard(ctx context.Context, b []byte) (any, error) {
	var req dashboardRequest
	if derpipc.Decode(b, &req) != nil {
		return nil, denied
	}
	if req.Draft == nil {
		return m.View().Data, nil
	}
	return m.Draft(ctx, *req.Draft)
}
func (m *Manager) admin(ctx context.Context, b []byte) (any, error) {
	var req adminRequest
	if derpipc.Decode(b, &req) != nil {
		return nil, denied
	}
	if req.Decision != nil {
		if _, err := m.Decide(ctx, *req.Decision); err != nil {
			return nil, err
		}
	}
	return m.View(), nil
}

func (m *Manager) Runner(name string) derpipc.Handler {
	return func(ctx context.Context, b []byte) (any, error) {
		var req d.Poll
		if derpipc.Decode(b, &req) != nil {
			return nil, denied
		}
		next, e := m.Poll(ctx, name, req)
		return d.Task{Plan: next}, e
	}
}

type localEndpoint struct {
	path    string
	uid     uint32
	handler derpipc.Handler
}

func Serve(ctx context.Context, m *Manager, serverUID, runnerUID uint32, name string, bridgeUID uint32) error {
	self := uint32(os.Geteuid())
	if !d.Name(name) || self == 0 || serverUID == 0 || runnerUID == 0 || serverUID == runnerUID || serverUID == self || runnerUID == self {
		return denied
	}
	entries := []localEndpoint{
		{derpipc.AdminSocket, self, m.admin}, {derpipc.ServerSocket, serverUID, m.dashboard}, {derpipc.RunnerSocket, runnerUID, m.Runner(name)},
	}
	if bridgeUID != 0 {
		if bridgeUID == self || bridgeUID == runnerUID || bridgeUID == serverUID {
			return denied
		}
		entries = append(entries, localEndpoint{derpipc.RemoteSocket, bridgeUID, func(ctx context.Context, b []byte) (any, error) {
			var req d.Poll
			if derpipc.Decode(b, &req) != nil || req.Report.Node == name {
				return nil, denied
			}
			// Only the dedicated bridge UID can attest a pin-verified remote
			// identity. It cannot report for the co-located runner.
			next, e := m.Poll(ctx, req.Report.Node, req)
			return d.Task{Plan: next}, e
		}})
	}
	live, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan error, len(entries))
	for _, entry := range entries {
		ln, fn, err := derpipc.Listen(entry.path, entry.uid, entry.handler)
		if err != nil {
			return err
		}
		go func(l net.Listener, h func(context.Context, net.Conn) error) { results <- derpipc.Serve(live, l, h) }(ln, fn)
	}
	err := <-results
	cancel()
	for i := 1; i < len(entries); i++ {
		err = errors.Join(err, <-results)
	}
	return err
}

func Command(ctx context.Context, args []string) (State, error) {
	var cmd adminRequest
	switch {
	case len(args) == 1 && args[0] == "status":
	case len(args) == 3 && d.ID(args[1]) && d.Digest(args[2]) && (args[0] == "approve" || args[0] == "reject" || args[0] == "commit"):
		cmd.Decision = &d.Decision{Action: args[0], ID: args[1], Digest: args[2]}
	default:
		return State{}, denied
	}
	var v State
	if err := derpipc.Call(ctx, derpipc.AdminSocket, cmd, &v); err != nil || !v.Data.Valid() {
		return State{}, denied
	}
	return v, nil
}

func UID(s string) (uint32, error) {
	i, e := strconv.ParseUint(s, 10, 31)
	if e != nil || i == 0 || strconv.FormatUint(i, 10) != s {
		return 0, denied
	}
	return uint32(i), nil
}
