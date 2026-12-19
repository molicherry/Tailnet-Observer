//go:build !windows

package embedded

// The dedicated service or Android app owns a 0700 directory and a 0600
// file. Neither the bootstrap proof nor the on-wire bearer is written here.
func protectMachine(data []byte, _, _ string, _ bool) ([]byte, error) {
	return data, nil
}
