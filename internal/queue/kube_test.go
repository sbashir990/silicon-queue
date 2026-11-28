package queue

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestKubernetesListAndConditionalDispatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("missing service account authentication")
		}
		switch r.Method {
		case http.MethodGet:
			if r.URL.Query().Get("labelSelector") != Selector || r.URL.Query().Get("limit") != "250" {
				t.Errorf("unexpected query: %s", r.URL.RawQuery)
			}
			if r.URL.Query().Get("continue") == "" {
				fmt.Fprint(w, `{"metadata":{"continue":"page+2"},"items":[{"metadata":{"name":"active"}}]}`)
				return
			}
			if r.URL.Query().Get("continue") != "page+2" {
				t.Error("continuation token corrupted")
			}
			fmt.Fprint(w, `{"items":[{"metadata":{"name":"queued","resourceVersion":"42"},"spec":{"suspend":true}}]}`)
		case http.MethodPatch:
			var patch Job
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				t.Error(err)
			}
			if r.URL.Path != "/jobs/queued" || patch.Metadata.ResourceVersion != "42" ||
				patch.Spec.Suspend || r.Header.Get("Content-Type") != "application/merge-patch+json" {
				t.Errorf("incorrect conditional patch: %+v", patch)
			}
			http.Error(w, "resource version changed", http.StatusConflict)
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	}))
	defer server.Close()
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("test-token"), 0600); err != nil {
		t.Fatal(err)
	}
	client := Client{http: server.Client(), jobsURL: server.URL + "/jobs", tokenPath: token}
	jobs, err := client.List(t.Context())
	if err != nil || len(jobs) != 2 || !jobs[1].Spec.Suspend {
		t.Fatalf("list result: %+v, %v", jobs, err)
	}
	decision := Decision{Name: jobs[1].Metadata.Name, Version: jobs[1].Metadata.ResourceVersion, Reason: "dispatch"}
	if err := client.Dispatch(t.Context(), decision); err == nil {
		t.Fatal("expected write conflict to propagate")
	}
}
