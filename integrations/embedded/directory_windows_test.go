//go:build windows

package embedded

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/test/testutil"
)

// A Windows caller can supply a drive or directory in a different case.
// A different filesystem object, alias or non-directory must still fail.
func TestEmbeddedWindowsDirectorySpelling(t *testing.T) {
	parent := testutil.TempDir(t)
	actual := filepath.Join(parent, "ObserverTestState")
	alt := filepath.Join(parent, "oBSERVERtESTsTATE")
	if err := os.Mkdir(actual, 0700); err != nil {
		t.Fatal("create test state")
	}
	agent := "ec-" + strings.Repeat("a", 32)
	real, err := filepath.EvalSymlinks(actual)
	if err != nil {
		t.Fatal("resolve test state")
	}
	file, err := queue(alt, agent)
	info, statErr := os.Lstat(alt)
	switch {
	case errors.Is(statErr, os.ErrNotExist):
		if !errors.Is(err, ingest.ErrEmbeddedBinding) || file != "" {
			t.Fatal("accepted a missing path on a case-sensitive volume")
		}
	case statErr != nil || !info.IsDir():
		t.Fatal("inspect test state")
	default:
		if err != nil || file != filepath.Join(real, "observer-private", agent+".sqlite") {
			t.Fatal("case-only variant of the same local directory was rejected")
		}
	}
	regular := filepath.Join(parent, "PlainFile")
	if err := os.WriteFile(regular, []byte("not a directory"), 0600); err != nil {
		t.Fatal("create control file")
	}
	for _, bad := range []string{filepath.Join(parent, "plainfile"), filepath.Join(parent, "missing"), parent + string(os.PathSeparator) + "." + string(os.PathSeparator) + "ObserverTestState"} {
		if file, err := queue(bad, agent); !errors.Is(err, ingest.ErrEmbeddedBinding) || file != "" {
			t.Fatal("invalid directory accepted")
		}
	}
}
