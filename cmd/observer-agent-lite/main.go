// Command observer-agent-lite prints a single passive, local snapshot.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const usage = `Usage: observer-agent-lite snapshot -tailnet-id <id> [-stdin]
Print one local, passive NodeSnapshot as JSON. No data is uploaded.
Use -stdin to read tailscale status --json instead of running the local CLI.`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, in io.ReadCloser, out, errOut io.Writer) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprintln(out, usage)
		return 0
	}
	if len(args) == 0 || args[0] != "snapshot" {
		fmt.Fprintln(errOut, usage)
		return 2
	}
	f := flag.NewFlagSet("snapshot", flag.ContinueOnError)
	// Never echo command-line input in parse errors.
	f.SetOutput(io.Discard)
	var tailnetID string
	var stdin bool
	f.Func("tailnet-id", "configured Tailnet namespace", func(id string) error {
		if tailnetID != "" || !lite.ValidTailnetID(id) {
			return protocol.ErrInvalidTailnetBinding
		}
		tailnetID = id
		return nil
	})
	f.BoolFunc("stdin", "read Tailscale status JSON from stdin", func(value string) error {
		if stdin || value != "true" {
			return errors.New("expected a single -stdin flag")
		}
		stdin = true
		return nil
	})
	err := f.Parse(args[1:])
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(out, usage)
		return 0
	}
	if err != nil || tailnetID == "" || f.NArg() != 0 {
		fmt.Fprintln(errOut, usage)
		return 2
	}
	var node protocol.NodeSnapshot
	if stdin {
		node, err = fromStdin(ctx, in, tailnetID)
	} else {
		node, err = lite.Collect(ctx, tailnetID)
	}
	if err != nil {
		fmt.Fprintln(errOut, "snapshot:", err)
		return 1
	}
	if err := json.NewEncoder(out).Encode(node); err != nil {
		fmt.Fprintln(errOut, "snapshot: cannot write JSON")
		return 1
	}
	return 0
}

func fromStdin(ctx context.Context, in io.ReadCloser, tailnetID string) (protocol.NodeSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return protocol.NodeSnapshot{}, err
	}
	// Interrupt a blocked pipe read when the user cancels the command.
	closed := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { closed <- in.Close() })
	raw, err := io.ReadAll(io.LimitReader(in, protocol.MaxUncompressedBatchBytes+1))
	if !stop() {
		if closeErr := <-closed; closeErr != nil {
			return protocol.NodeSnapshot{}, errors.New("could not close standard input after cancellation")
		}
	}
	if ctx.Err() != nil {
		return protocol.NodeSnapshot{}, ctx.Err()
	}
	if err != nil {
		return protocol.NodeSnapshot{}, errors.New("cannot read Tailscale status from standard input")
	}
	return lite.ParseStatus(raw, tailnetID)
}
