package pikapika

import (
	"net/http"
	"testing"
)

func TestChangeProxyUrlPreservesTransportTuning(t *testing.T) {
	oldClientTransport := client.Transport
	oldImageTransport := imageHttpClient.Transport
	t.Cleanup(func() {
		client.Transport = oldClientTransport
		imageHttpClient.Transport = oldImageTransport
	})

	for _, proxyURL := range []string{"", "http://127.0.0.1:1080"} {
		changeProxyUrl(proxyURL)
		imageTransport, ok := imageHttpClient.Transport.(*http.Transport)
		if !ok {
			t.Fatalf("image transport type = %T", imageHttpClient.Transport)
		}
		if !imageTransport.ForceAttemptHTTP2 {
			t.Fatal("image transport must keep HTTP/2 enabled")
		}
		if imageTransport.MaxIdleConnsPerHost != 10 ||
			imageTransport.MaxConnsPerHost != 10 {
			t.Fatalf("image transport limits = idle %d, total %d",
				imageTransport.MaxIdleConnsPerHost, imageTransport.MaxConnsPerHost)
		}
		if _, ok := client.Transport.(*http.Transport); !ok {
			t.Fatalf("api transport type = %T", client.Transport)
		}
	}
}
