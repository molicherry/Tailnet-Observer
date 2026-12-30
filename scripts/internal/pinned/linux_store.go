package pinned

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
)

// The same upstream bytes were reviewed at both the Legacy (1.106.4)
// and Current (1.106.6) pins. Revisit ADR-0122 before changing either
// pin. A rollback preserves the live state without copying back secrets.
var linuxStoreFiles = [...]struct{ name, sha string }{
	{"ipn/store/stores.go", "0f68a57ebdda43ad81e341f7c96e57dfa03d7658ffa169fddf5e6532b7f00efe"},
	{"ipn/ipnlocal/profiles.go", "4e6a67d855b82e492123bc18f7b3cdc6075ceaf2176476057eff419281b6b585"},
	{"ipn/prefs.go", "df8a5c5b8aff593220be514c9df0578e6d57432716cd2790bdeb236a4a06212b"},
	{"types/persist/persist.go", "b9331c3e4472d8061e6abb28dc24069a62ffb32f5bf0828432dfcddbd1530b2f"},
	{"cmd/tailscaled/tailscaled.service", "b975caad21103ab3086998b56e0003181e7473819921226bb22d243a4df7e7f6"},
	{"atomicfile/atomicfile.go", "cda4b5158a3787d5af6926a25c938767a46f5b6108f76ec79f0e6b3815bf0747"},
}

func checkLinuxStorage(ctx context.Context, src string) error {
	for _, f := range linuxStoreFiles {
		if e := ctx.Err(); e != nil {
			return e
		}
		path := filepath.Join(src, f.name)
		st, e := os.Lstat(path)
		if e != nil || !st.Mode().IsRegular() || st.Size() > 2<<20 {
			return fmt.Errorf("unavailable Linux compatibility input %s", f.name)
		}
		data, e := os.ReadFile(path)
		if e != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != f.sha {
			return fmt.Errorf("unreviewed Linux compatibility input %s", f.name)
		}
	}
	return nil
}
