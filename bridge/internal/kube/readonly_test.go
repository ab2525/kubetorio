package kube

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"k8s.io/client-go/rest"
)

func TestReadOnlyConfigAllowsGetOnly(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	defer server.Close()

	client, err := rest.HTTPClientFor(ReadOnlyConfig(&rest.Config{Host: server.URL}))
	if err != nil {
		t.Fatalf("HTTPClientFor: %v", err)
	}

	response, err := client.Get(server.URL + "/api/v1/pods")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET status = %d", response.StatusCode)
	}

	response, err = client.Post(server.URL+"/api/v1/namespaces/default/pods", "application/json", strings.NewReader(`{}`))
	if err == nil {
		_ = response.Body.Close()
		t.Fatal("POST succeeded, want read-only transport error")
	}
	if !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("POST error = %v, want read-only", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(methods) != 1 || methods[0] != http.MethodGet {
		t.Fatalf("server saw methods %v, want only GET", methods)
	}
}

func TestReadOnlyConfigDoesNotMutateInput(t *testing.T) {
	original := &rest.Config{Host: "https://example.invalid"}
	wrapped := ReadOnlyConfig(original)
	if wrapped == original {
		t.Fatal("ReadOnlyConfig returned the same config")
	}
	if original.WrapTransport != nil {
		t.Fatal("ReadOnlyConfig mutated the input config")
	}
	if ReadOnlyConfig(nil) != nil {
		t.Fatal("ReadOnlyConfig(nil) should be nil")
	}
}
