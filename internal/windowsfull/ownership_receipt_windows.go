package windowsfull

import (
	"crypto/sha256"
	"fmt"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

// OwnershipReceipt correlates the private child pipe with a fresh, protected
// committed record. It confers no authority on its own. It is not a status
// command, a logged diagnostic, a credential or a reusable approval.
func OwnershipReceipt(id, version string) string {
	product, _ := release.WindowsStockProduct(version)
	if product == "" || !ownershipID(id) {
		return ""
	}
	h := sha256.Sum256([]byte("observer/ownership/v1\x00" + id + "\x00" + product))
	return fmt.Sprintf("OWN1 %x\n", h)
}
