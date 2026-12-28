package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGenerate3DMeshyBranch(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("VORTELIO_HOME", home)
	t.Setenv("MESHY_API_KEY", "test-key")

	var hosts []string
	var created string
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
		hosts = append(hosts, r.URL.Host)
		header := http.Header{}
		body := "glTF-bytes"
		switch {
		case r.Method == "POST":
			b, _ := io.ReadAll(r.Body)
			created = string(b)
			header.Set("Retry-After", "1")
			body = `{"id":"task-1"}`
		case strings.HasSuffix(r.URL.Path, "/tasks/task-1"):
			body = `{"status":"SUCCEEDED","output":{"model_urls":{"glb":"https://assets.example/model.glb"}}}`
		}
		return &http.Response{StatusCode: 200, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	m := newMediaProvider(nil)
	// An input image is never sent to the text-only provider.
	m.generate3D(`{"prompt":"a chair","input_file":"missing.png"}`)
	if len(hosts) != 0 {
		t.Fatalf("input_file: unexpected requests to %v", hosts)
	}

	out, err := m.generate3D(`{"prompt":"a chair","model":"triposr"}`)
	if err != nil {
		t.Fatal(err)
	}
	var res struct{ Path string }
	json.Unmarshal([]byte(out), &res)
	if !strings.HasPrefix(res.Path, home) || !strings.HasSuffix(res.Path, ".glb") {
		t.Fatalf("path = %q", res.Path)
	}
	if !strings.Contains(created, `"ai_model":"latest"`) {
		t.Fatalf("local model name must not reach Meshy: %s", created)
	}
}
