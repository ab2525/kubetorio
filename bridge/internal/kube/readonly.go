package kube

import (
	"fmt"
	"net/http"

	"k8s.io/client-go/rest"
)

// ReadOnlyConfig returns a copy of config whose transport refuses every
// request other than GET. Kubernetes get, list and watch are all GET, so the
// informers keep working while mutating calls fail before they reach the
// network. The caller's config is not modified.
func ReadOnlyConfig(config *rest.Config) *rest.Config {
	if config == nil {
		return nil
	}
	out := rest.CopyConfig(config)
	previous := out.WrapTransport
	out.WrapTransport = func(rt http.RoundTripper) http.RoundTripper {
		if previous != nil {
			rt = previous(rt)
		}
		return readOnlyRoundTripper{next: rt}
	}
	return out
}

type readOnlyRoundTripper struct {
	next http.RoundTripper
}

func (rt readOnlyRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Method != http.MethodGet {
		if request.Body != nil {
			_ = request.Body.Close()
		}
		return nil, fmt.Errorf("kube: read-only mode: %s %s denied (only get/list/watch)", request.Method, request.URL.Path)
	}
	return rt.next.RoundTrip(request)
}

var _ http.RoundTripper = readOnlyRoundTripper{}
