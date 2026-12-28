//go:build !linux

package manager

import "context"

// ControlBackup requires the protected Linux Manager state volume.
func ControlBackup(context.Context, []string) (HistoryReceipt, error) {
	return HistoryReceipt{}, denied
}
