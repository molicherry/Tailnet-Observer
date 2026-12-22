package sdk

import (
	"crypto/rand"
	"errors"
	"net/http"
	"net/url"
	"testing"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestSamplingHeaderRequiresPrivateChannel(t *testing.T) {
	for _, channel := range []TransportChannel{ChannelVerifiedTailnet, ChannelAuthorizedPublicFallback, ""} {
		for _, seconds := range []int{-1, 0, 1, 10, 15, 30, 60} {
			client := &VerifiedHTTPClient{
				HTTPClient: &http.Client{},
				BaseURL:    &url.URL{Scheme: "https", Host: "server.example.test"},
				Channel:    channel,
			}
			token := protocol.NewSecretString(rand.Text())
			up, err := NewHTTPUploader(HTTPUploaderConfig{
				PrivateSampleSeconds: seconds, Client: client, Credentials: protocol.CredentialInput{Token: token},
			})
			token.Clear()
			if seconds == 0 || channel == ChannelVerifiedTailnet && (seconds == 10 || seconds == 15 || seconds == 30) {
				if err != nil || up.sampleSeconds != seconds {
					t.Fatal("valid sampling interval was lost")
				}
				up.Scrub()
			} else if up != nil || !errors.Is(err, ErrInvalidDialPolicy) {
				t.Fatal("invalid interval or fallback accepted sampling header")
			}
		}
	}
}
