package jenkins

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGetViews(t *testing.T) {
	var path, tree string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		tree = r.URL.Query().Get("tree")
		fmt.Fprint(w, `{"views":[
			{"name":"All","description":"All jobs","url":"http://ci/"},
			{"name":"Builds","description":"Build jobs","url":"http://ci/view/Builds/"},
			{"name":"Ops","description":"Operations","url":"http://ci/view/Ops/"}
		]}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, true)
	views, err := client.GetViews(context.Background())
	if err != nil {
		t.Fatalf("GetViews() error = %v", err)
	}
	if path != "/api/json" {
		t.Errorf("path = %q, want /api/json", path)
	}
	if tree != "views[name,description,url]" {
		t.Errorf("tree = %q, want views tree", tree)
	}
	if len(views) != 3 || views[1].Name != "Builds" || views[1].Description != "Build jobs" {
		t.Errorf("views = %+v, want All/Builds/Ops", views)
	}
}

func TestGetViewJobs(t *testing.T) {
	var path, tree string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		tree = r.URL.Query().Get("tree")
		fmt.Fprint(w, `{"jobs":[
			{"_class":"hudson.model.FreeStyleProject","name":"demo","color":"red","lastBuild":{"number":7,"result":"FAILURE","building":false}},
			{"_class":"com.cloudbees.hudson.plugins.folder.Folder","name":"team","fullName":"team","color":"blue"},
			{"_class":"org.jenkinsci.plugins.workflow.job.WorkflowJob","name":"api","fullName":"api","color":"blue_anime"}
		]}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, true)
	jobs, err := client.GetViewJobs(context.Background(), "Builds")
	if err != nil {
		t.Fatalf("GetViewJobs() error = %v", err)
	}
	if path != "/view/Builds/api/json" {
		t.Errorf("path = %q, want /view/Builds/api/json", path)
	}
	if !strings.Contains(tree, "lastBuild[number,result") {
		t.Errorf("tree = %q, want lastBuild fields", tree)
	}
	if len(jobs) != 3 {
		t.Fatalf("jobs = %d, want 3", len(jobs))
	}
	if jobs[0].Name != "team" || !jobs[0].IsFolder {
		t.Errorf("first job = %+v, want folder first", jobs[0])
	}
	byName := map[string]JobSummary{}
	for _, job := range jobs {
		byName[job.Name] = job
	}
	if byName["demo"].Status != StatusFailure || byName["demo"].FullName != "demo" {
		t.Errorf("demo = %+v, want failure with inferred fullName", byName["demo"])
	}
	if byName["api"].Status != StatusBuilding || !byName["api"].Building {
		t.Errorf("api = %+v, want building", byName["api"])
	}
}

func TestGetViewJobsEscapesName(t *testing.T) {
	var escaped string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		escaped = r.URL.EscapedPath()
		fmt.Fprint(w, `{"jobs":[]}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, true)
	if _, err := client.GetViewJobs(context.Background(), "Release 1.0"); err != nil {
		t.Fatalf("GetViewJobs() error = %v", err)
	}
	if escaped != "/view/Release%201.0/api/json" {
		t.Errorf("escaped path = %q, want /view/Release%%201.0/api/json", escaped)
	}
}

func TestGetViewJobsEmpty(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"jobs":[]}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, true)
	_, err := client.GetViewJobs(context.Background(), "  ")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Kind != ErrInvalidConfig {
		t.Fatalf("error = %v, want invalid_config", err)
	}
	if calls.Load() != 0 {
		t.Errorf("server calls = %d, want 0", calls.Load())
	}
}

const listViewFixture = `<?xml version='1.1' encoding='UTF-8'?>
<hudson.model.ListView>
  <name>Builds</name>
  <description>Build jobs</description>
  <jobNames>
    <string>demo</string>
  </jobNames>
  <columns>
    <hudson.views.StatusColumn/>
    <hudson.views.JobColumn/>
  </columns>
  <includeRegex></includeRegex>
  <recurse>false</recurse>
</hudson.model.ListView>`

func TestAddJobToView(t *testing.T) {
	var (
		saves []string
		calls atomic.Int32
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/view/Builds/config.xml" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPost {
			calls.Add(1)
			body, _ := io.ReadAll(r.Body)
			saves = append(saves, string(body))
			w.WriteHeader(http.StatusOK)
			return
		}
		fmt.Fprint(w, listViewFixture)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, false)
	ctx := context.Background()

	added, err := client.AddJobToView(ctx, "Builds", "team/api")
	if err != nil {
		t.Fatalf("AddJobToView() error = %v", err)
	}
	if !added {
		t.Error("added = false, want true")
	}
	if calls.Load() != 1 || len(saves) != 1 {
		t.Fatalf("saves = %d, want 1", calls.Load())
	}
	if !strings.Contains(saves[0], "<string>team/api</string>") {
		t.Errorf("saved XML missing appended job: %s", saves[0])
	}
	if !strings.Contains(saves[0], "<string>demo</string>") {
		t.Errorf("saved XML must keep existing jobs: %s", saves[0])
	}

	added, err = client.AddJobToView(ctx, "Builds", "demo")
	if err != nil {
		t.Fatalf("AddJobToView(existing) error = %v", err)
	}
	if added {
		t.Error("added = true, want false no-op for existing job")
	}
	if calls.Load() != 1 {
		t.Errorf("saves = %d, want still 1 (no-op must not write)", calls.Load())
	}
}

func TestAddJobToViewRejectsNonListView(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<?xml version='1.1' encoding='UTF-8'?>
<hudson.model.AllView>
  <name>All</name>
</hudson.model.AllView>`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, false)
	_, err := client.AddJobToView(context.Background(), "All", "demo")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Kind != ErrInvalidConfig {
		t.Fatalf("error = %v, want invalid_config", err)
	}
}

func TestAddJobToViewRespectsReadOnly(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, listViewFixture)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, true)
	added, err := client.AddJobToView(context.Background(), "Builds", "team/api")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Kind != ErrReadOnly {
		t.Fatalf("error = %v, want read_only", err)
	}
	if added {
		t.Error("added = true, want false on read-only")
	}
	if calls.Load() != 0 {
		t.Errorf("server calls = %d, want 0", calls.Load())
	}
}
