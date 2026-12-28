package cloud

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/vortelio/vortelio/internal/version"
)

// Meshy text-to-3D (API v2) is asynchronous: create a task, poll it, then
// download the GLB.

var (
	meshyBaseURL      = "https://api.meshy.ai/openapi/v2"
	meshyPollInterval = 5 * time.Second
	meshyTimeout      = 10 * time.Minute
)

// meshyMaxPollErrors is how many polls in a row may fail before giving up on a
// task that has already been paid for.
const meshyMaxPollErrors = 5

type meshyTask struct {
	ID     string `json:"id"`
	Result string `json:"result"`
	Status string `json:"status"`
	Output struct {
		ModelURLs struct {
			GLB string `json:"glb"`
		} `json:"model_urls"`
	} `json:"output"`
	TaskError struct {
		Message string `json:"message"`
	} `json:"task_error"`
}

// meshyDo sends one request and returns the body and headers of a 2xx answer.
// An empty key sends no Authorization header (signed asset URLs).
func meshyDo(method, url, key string, body []byte) ([]byte, http.Header, error) {
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "Vortelio/"+version.Version)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := mediaHTTP.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, apiErr(raw))
	}
	return raw, resp.Header, nil
}

func genMeshy(key, model, prompt string) ([]byte, string, error) {
	body, _ := json.Marshal(map[string]interface{}{
		"prompt":         prompt,
		"ai_model":       model,
		"should_texture": true,
		"texture_model":  "meshy-7",
		// Without a remesh the mesh has millions of faces, too heavy to preview inline.
		"should_remesh":  true,
		"target_formats": []string{"glb"},
	})
	raw, header, err := meshyDo("POST", meshyBaseURL+"/text-to-3d", key, body)
	if err != nil {
		return nil, "", fmt.Errorf("meshy: %w", err)
	}
	var created meshyTask
	if err := json.Unmarshal(raw, &created); err != nil {
		return nil, "", fmt.Errorf("meshy: invalid response: %w", err)
	}
	id := created.ID
	if id == "" {
		id = created.Result
	}
	if id == "" {
		return nil, "", fmt.Errorf("meshy: no task id (%s)", truncate(string(raw), 200))
	}

	deadline := time.Now().Add(meshyTimeout)
	failures := 0
	for {
		wait := meshyPollInterval
		if s, err := strconv.Atoi(header.Get("Retry-After")); err == nil && s > 0 {
			wait = time.Duration(s) * time.Second
		}
		if time.Now().Add(wait).After(deadline) {
			return nil, "", fmt.Errorf("meshy: task %s not finished after %s", id, meshyTimeout)
		}
		time.Sleep(wait)

		var task meshyTask
		raw, header, err = meshyDo("GET", meshyBaseURL+"/tasks/"+id, key, nil)
		if err == nil {
			err = json.Unmarshal(raw, &task)
		}
		if err != nil {
			failures++
			if failures >= meshyMaxPollErrors {
				return nil, "", fmt.Errorf("meshy: task %s: %w", id, err)
			}
			continue
		}
		failures = 0

		switch task.Status {
		case "SUCCEEDED":
			url := task.Output.ModelURLs.GLB
			if url == "" {
				return nil, "", fmt.Errorf("meshy: task %s returned no GLB", id)
			}
			glb, _, err := meshyDo("GET", url, "", nil)
			if err != nil {
				return nil, "", fmt.Errorf("meshy: task %s download: %w", id, err)
			}
			return glb, "glb", nil
		case "FAILED", "CANCELED":
			return nil, "", fmt.Errorf("meshy: task %s %s: %s", id, task.Status, task.TaskError.Message)
		}
	}
}
