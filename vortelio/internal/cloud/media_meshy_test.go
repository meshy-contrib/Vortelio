package cloud

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vortelio/vortelio/internal/version"
)

// meshyServer fakes the Meshy API; polls are answered in order, then repeat.
func meshyServer(t *testing.T, createStatus int, polls ...string) *[]string {
	t.Helper()
	var calls []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if ua := r.Header.Get("User-Agent"); ua != "Vortelio/"+version.Version {
			t.Errorf("User-Agent = %q", ua)
		}
		wantAuth := "Bearer test-key"
		if r.URL.Path == "/model.glb" {
			wantAuth = ""
		}
		if got := r.Header.Get("Authorization"); got != wantAuth {
			t.Errorf("%s Authorization = %q", r.URL.Path, got)
		}
		switch {
		case r.Method == "POST" && r.URL.Path == "/text-to-3d":
			var body map[string]interface{}
			json.NewDecoder(r.Body).Decode(&body)
			if body["prompt"] != "a chair" || body["ai_model"] != "latest" || body["texture_model"] != "meshy-7" || body["mode"] != nil {
				t.Errorf("create body = %v", body)
			}
			w.WriteHeader(createStatus)
			if createStatus >= 300 {
				w.Write([]byte(`{"message":"Insufficient funds"}`))
				return
			}
			w.Write([]byte(`{"id":"task-1","result":"task-1","status":"PENDING"}`))
		case r.URL.Path == "/tasks/task-1":
			p := polls[0]
			if len(polls) > 1 {
				polls = polls[1:]
			}
			if p == "500" {
				w.WriteHeader(500)
				return
			}
			w.Write([]byte(strings.ReplaceAll(p, "BASE", srv.URL)))
		case r.URL.Path == "/model.glb":
			w.Write([]byte("glTF-bytes"))
		default:
			w.WriteHeader(404)
		}
	}))
	base, interval, timeout := meshyBaseURL, meshyPollInterval, meshyTimeout
	meshyBaseURL, meshyPollInterval, meshyTimeout = srv.URL, time.Millisecond, time.Second
	t.Cleanup(func() {
		meshyBaseURL, meshyPollInterval, meshyTimeout = base, interval, timeout
		srv.Close()
	})
	return &calls
}

const meshyDone = `{"status":"SUCCEEDED","output":{"model_urls":{"glb":"BASE/model.glb"}}}`

func TestMeshySubmitPollDownload(t *testing.T) {
	calls := meshyServer(t, 202, `{"status":"PENDING","output":null,"task_error":null}`, "500", `{"status":"IN_PROGRESS"}`, meshyDone)
	data, ext, err := GenerateMedia("meshy_3d", "test-key", "", "a chair")
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "glTF-bytes" || ext != "glb" {
		t.Fatalf("got %q %q", data, ext)
	}
	want := "POST /text-to-3d,GET /tasks/task-1,GET /tasks/task-1,GET /tasks/task-1,GET /tasks/task-1,GET /model.glb"
	if got := strings.Join(*calls, ","); got != want {
		t.Fatalf("calls = %s", got)
	}
}

func TestMeshyErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		poll   string
		want   string
	}{
		{"create rejected", 402, "", "HTTP 402: Insufficient funds"},
		{"task failed", 202, `{"status":"FAILED","task_error":{"message":"boom"}}`, "task task-1 FAILED: boom"},
		{"polls keep failing", 202, "500", "task task-1: HTTP 500"},
		{"no glb", 202, `{"status":"SUCCEEDED","output":{"model_urls":{}}}`, "returned no GLB"},
		{"download fails", 202, `{"status":"SUCCEEDED","output":{"model_urls":{"glb":"http://127.0.0.1:1/model.glb"}}}`, "task task-1 download:"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			meshyServer(t, c.status, c.poll)
			_, _, err := GenerateMedia("meshy_3d", "test-key", "", "a chair")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

func TestMeshyTimeout(t *testing.T) {
	meshyServer(t, 202, `{"status":"IN_PROGRESS"}`)
	meshyTimeout = 20 * time.Millisecond
	_, _, err := GenerateMedia("meshy_3d", "test-key", "", "a chair")
	if err == nil || !strings.Contains(err.Error(), "task task-1 not finished") {
		t.Fatalf("err = %v", err)
	}
}

func TestMeshyIsOptIn(t *testing.T) {
	t.Setenv("VORTELIO_HOME", t.TempDir())
	t.Setenv("MESHY_API_KEY", "")
	if _, _, ok := ConfiguredMediaProvider("3d"); ok {
		t.Fatal("no key: expected no cloud 3D provider")
	}
	t.Setenv("MESHY_API_KEY", "env-key")
	p, key, ok := ConfiguredMediaProvider("3d")
	if !ok || p.ID != "meshy_3d" || key != "env-key" {
		t.Fatalf("env key: got %q %q %v", p.ID, key, ok)
	}
	if err := SaveKey("meshy_3d", "saved-key"); err != nil {
		t.Fatal(err)
	}
	if _, key, _ := ConfiguredMediaProvider("3d"); key != "saved-key" {
		t.Fatalf("saved key should win over env, got %q", key)
	}
	if err := SaveKey("fal_3d", "fal-key"); err != nil {
		t.Fatal(err)
	}
	if p, _, _ := ConfiguredMediaProvider("3d"); p.ID != "fal_3d" {
		t.Fatalf("fal.ai key must keep precedence, got %q", p.ID)
	}
}
