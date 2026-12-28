package sdk

import (
	"crypto/rand"
	"errors"
	"net/http"
	"net/url"
	"testing"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestClientVersionRequiresPrivateChannel(t *testing.T) {
	for _, channel := range []TransportChannel{ChannelVerifiedTailnet, ChannelAuthorizedPublicFallback, ""} {
		for _, version := range []string{"24e", "v1.0.1", "test.invalid", "24e\r\n", "24a,24b"} {
			client := &VerifiedHTTPClient{HTTPClient: &http.Client{}, BaseURL: &url.URL{Scheme: "https", Host: "server.example.test"}, Channel: channel}
			token := protocol.NewSecretString(rand.Text())
			up, err := NewHTTPUploader(HTTPUploaderConfig{Client: client, Credentials: protocol.CredentialInput{Token: token}, PrivateClientVersion: version})
			token.Clear()
			if protocol.ValidObserverVersion(version) && channel == ChannelVerifiedTailnet {
				if err != nil || up.clientVersion != version {
					t.Fatal("private client version lost")
				}
				up.Scrub()
			} else if up != nil || !errors.Is(err, ErrInvalidDialPolicy) {
				t.Fatal("invalid client version or public version accepted")
			}
		}
	}
}

func TestQueueHealthRequiresPrivateVersion(t *testing.T) {
	for _, channel := range []TransportChannel{ChannelVerifiedTailnet, ChannelAuthorizedPublicFallback, ""} {
		client := &VerifiedHTTPClient{HTTPClient: &http.Client{}, BaseURL: &url.URL{Scheme: "https", Host: "server.example.test"}, Channel: channel}
		token := protocol.NewSecretString(rand.Text())
		up, err := NewHTTPUploader(HTTPUploaderConfig{Client: client, Credentials: protocol.CredentialInput{Token: token}})
		token.Clear()
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = up.SendBatchWithFeedback(t.Context(), protocol.TelemetryBatch{}, &protocol.QueueHealth{}, nil)
		up.Scrub()
		if !errors.Is(err, ErrInvalidDialPolicy) {
			t.Fatal("queue report without private version", channel)
		}
	}
}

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
