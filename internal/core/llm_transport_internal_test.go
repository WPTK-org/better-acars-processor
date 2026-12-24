package core

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"testing/synctest"
	"time"
)

// A server that takes the connection and never answers the TLS handshake is
// given up, though the request that dialled it has long ended: net/http keeps a
// dial going for the next request.
func TestModelClientsGiveUpAStalledHandshake(t *testing.T) {
	for name, newClient := range map[string]func() *http.Client{
		"model":    func() *http.Client { return newLLMClient(false) },
		"sign-in":  func() *http.Client { return newIdentityClient(false) },
		"platform": func() *http.Client { return newIdentityClient(true) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := newClient()
				ended := make(chan struct{})
				client.Transport.(*http.Transport).DialContext = func(context.Context, string, string) (net.Conn, error) {
					ours, theirs := net.Pipe()
					go func() {
						_, _ = io.Copy(io.Discard, theirs)
						close(ended)
					}()
					return ours, nil
				}
				// Ends the dial of a client that would not, and so the bubble.
				defer client.CloseIdleConnections()
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://model.invalid", nil)
				if err != nil {
					t.Fatal(err)
				}
				if resp, err := client.Do(req); err == nil {
					_ = resp.Body.Close()
					t.Fatal("no error")
				}
				select {
				case <-ended:
				case <-time.After(time.Hour):
					t.Error("the connection is still open an hour later")
				}
			})
		})
	}
}
