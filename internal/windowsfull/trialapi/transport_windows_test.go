package trialapi

import (
	"errors"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestNoUnverifiedPipe(t *testing.T) {
	for _, cause := range []error{errors.New("denied"), nil} {
		tr := Transport(windowsfull.Installation{}, cause)
		if tr.Proxy != nil || !tr.DisableKeepAlives || !tr.DisableCompression || tr.MaxResponseHeaderBytes == 0 {
			t.Fatal("unsafe local transport")
		}
		for _, address := range []string{"local-tailscaled.sock:80", "untrusted.invalid:80"} {
			if c, err := tr.DialContext(t.Context(), "tcp", address); err == nil || cause != nil && !errors.Is(err, cause) || c != nil {
				t.Fatal("opened an unverified pipe")
			}
		}
		tr.CloseIdleConnections()
	}
}
