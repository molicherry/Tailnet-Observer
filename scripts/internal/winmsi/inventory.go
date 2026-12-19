package winmsi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	bom "github.com/molicherry/Tailnet-Observer/scripts/internal/cyclonedx"
)

const (
	archiveHash      = "07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51"
	inventoryName    = "Observer-Setup-x64.cdx.json"
	maxInstallerSize = 256 << 20
)

var errInventory = errors.New("Windows installer inventory could not be verified")

// Only the final local MSI produced by the builder is read. No installer
// action is invoked.
func installerDigest(ctx context.Context, dir string) (digest [32]byte, err error) {
	root, err := payloadRoot(ctx, dir)
	if err != nil {
		return digest, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	f, err := measureFile(ctx, root, fileName, maxInstallerSize, io.Discard)
	return f.Sum, err
}

func payloadRoot(ctx context.Context, dir string) (*os.Root, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return nil, errInventory
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errInventory
	}
	return root, nil
}

// name is always drawn from the fixed build plan. Keep the handle, file
// metadata and measured contents together, including the inner BUILD.txt.
func measureFile(ctx context.Context, root *os.Root, name string, limit int64, extra io.Writer) (result file, err error) {
	if err := ctx.Err(); err != nil {
		return file{}, err
	}
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > limit {
		return file{}, errInventory
	}
	f, err := root.Open(name)
	if err != nil {
		return file{}, errInventory
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(st, actual) || actual.Size() != st.Size() {
		return file{}, errInventory
	}
	sum := sha256.New()
	dest := io.MultiWriter(sum, extra)
	buf := make([]byte, 64<<10)
	for remaining := st.Size(); remaining > 0; {
		if err := ctx.Err(); err != nil {
			return file{}, err
		}
		n, e := io.ReadFull(f, buf[:min(remaining, int64(len(buf)))])
		if e != nil {
			return file{}, errInventory
		}
		if _, e := dest.Write(buf[:n]); e != nil {
			return file{}, errInventory
		}
		remaining -= int64(n)
	}
	after, err := root.Lstat(name)
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(st, after) || st.Size() != after.Size() || !st.ModTime().Equal(after.ModTime()) {
		return file{}, errInventory
	}
	return file{Name: name, Size: st.Size(), Sum: [32]byte(sum.Sum(nil))}, ctx.Err()
}

// files is the ordered plan whose IDs, sizes and digests were checked against
// the cabinet extracted from the finished installer, never a directory scan.
func packageInventory(ctx context.Context, digest [32]byte, files []file) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(files) != len(payload) || digest == ([32]byte{}) {
		return nil, errInventory
	}
	doc := bom.New("file", fileName, digest,
		bom.Property{Name: "observer:scope", Value: "Windows x64 development installer payload after cabinet readback. File evidence only. Incomplete."},
		bom.Property{Name: "observer:release-target", Value: kitVersion},
		bom.Property{Name: "observer:windows-arch", Value: "amd64"},
	)
	doc.Metadata.Component.Version = installerVersion
	for i, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if f.Name != payload[i] || f.ID != fmt.Sprintf("F%03d", i+1) || f.Size <= 0 || f.Size > 128<<20 || f.Sum == ([32]byte{}) {
			return nil, errInventory
		}
		item := bom.Component{Type: "file", Name: f.Name,
			Hashes: []bom.Hash{{Algorithm: "SHA-256", Content: hex.EncodeToString(f.Sum[:])}},
			Properties: []bom.Property{
				{Name: "observer:msi-file-id", Value: f.ID},
				{Name: "observer:uncompressed-bytes", Value: strconv.FormatInt(f.Size, 10)},
			}}
		if f.Name == "wintun.dll" {
			if !windowsfull.MatchesPinnedWintun("amd64", f.Size, f.Sum) {
				return nil, errInventory
			}
			item.Version = "0.14.1"
			item.Properties = append(item.Properties, bom.Property{Name: "observer:original-wintun-archive-sha256", Value: archiveHash})
		}
		doc.Components = append(doc.Components, item)
	}
	return doc.Marshal()
}

func writeInventory(ctx context.Context, dir string, files []file) error {
	digest, err := installerDigest(ctx, dir)
	if err != nil {
		return err
	}
	b, err := packageInventory(ctx, digest, files)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, inventoryName), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return errInventory
	}
	n, e := f.Write(b)
	if err := errors.Join(e, f.Sync(), f.Close()); err != nil {
		return err
	}
	if n != len(b) {
		return io.ErrShortWrite
	}
	return ctx.Err()
}
