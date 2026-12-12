// Command observer-server currently manages an isolated local snapshot store.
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
	"path/filepath"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdin, os.Stdout)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "observer-server:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) (err error) {
	const usage = "usage: observer-server <import-local|nodes> -tailnet-id ID [-data-dir DIR]"
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		_, err := fmt.Fprintln(out, usage)
		return err
	}
	if len(args) == 0 || (args[0] != "import-local" && args[0] != "nodes") {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	tn := fs.String("tailnet-id", "", "local network label")
	dir := fs.String("data-dir", "server/data/local", "private local database directory")
	if fs.Parse(args[1:]) != nil || fs.NArg() != 0 || *dir == "" || !ingest.ValidID(*tn) {
		return errors.New(usage)
	}
	path := filepath.Join(*dir, "local-snapshots.sqlite")
	if args[0] == "nodes" {
		if _, err := os.Stat(path); err != nil {
			return errors.New("local database unavailable; first import a Lite snapshot")
		}
	}
	db, err := storage.Open(ctx, path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	enc := json.NewEncoder(out)
	if args[0] == "import-local" {
		ack, err := server.ImportLocal(ctx, db, *tn, in)
		if err != nil {
			return err
		}
		return enc.Encode(ack)
	}
	nodes, err := db.Nodes(ctx, *tn)
	if err != nil {
		return err
	}
	return enc.Encode(nodes)
}
