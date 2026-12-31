package jenkins

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const gitParameterClass = "net.uaznia.lukanus.hudson.plugins.gitparameter.GitParameterDefinition"

func TestGetJobMarksGitParameter(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"name":"demo","fullName":"demo","property":[{"parameterDefinitions":[
			{"name":"Branch","type":"GitParameterDefinition","_class":"`+gitParameterClass+`","description":"git分支","defaultParameterValue":{"value":"*/master"}},
			{"name":"ENV","type":"ChoiceParameterDefinition","_class":"hudson.model.ChoiceParameterDefinition","choices":["dev","prod"],"defaultParameterValue":{"value":"dev"}}
		]}]}`)
	}))
	defer server.Close()

	job, err := newTestClient(t, server.URL, true).GetJob(context.Background(), "demo")
	if err != nil {
		t.Fatalf("GetJob() error = %v", err)
	}
	if len(job.Parameters) != 2 {
		t.Fatalf("parameters = %d, want 2", len(job.Parameters))
	}
	if !job.Parameters[0].GitOption {
		t.Errorf("Branch gitOption = false, want true")
	}
	if job.Parameters[0].DefaultValue != "*/master" {
		t.Errorf("Branch default = %q, want */master", job.Parameters[0].DefaultValue)
	}
	if job.Parameters[1].GitOption {
		t.Errorf("ENV gitOption = true, want false")
	}
}

func TestGetParameterOptionsGitParameter(t *testing.T) {
	var fillCalls atomic.Int32
	var crumbCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/team/job/demo/api/json":
			fmt.Fprint(w, `{"name":"demo","fullName":"team/demo","property":[{"parameterDefinitions":[
				{"name":"Branch","type":"GitParameterDefinition","_class":"`+gitParameterClass+`","defaultParameterValue":{"value":"*/master"}}
			]}]}`)
		case "/crumbIssuer/api/json":
			crumbCalls.Add(1)
			fmt.Fprint(w, `{"crumb":"crumb-1","crumbRequestField":"Jenkins-Crumb"}`)
		case "/job/team/job/demo/descriptorByName/" + gitParameterClass + "/fillValueItems":
			fillCalls.Add(1)
			if r.Method != http.MethodPost {
				t.Errorf("fillValueItems method = %s, want POST", r.Method)
			}
			if r.URL.Query().Get("param") != "Branch" {
				t.Errorf("param = %q, want Branch", r.URL.Query().Get("param"))
			}
			if r.Header.Get("Jenkins-Crumb") != "crumb-1" {
				t.Errorf("crumb header = %q, want crumb-1", r.Header.Get("Jenkins-Crumb"))
			}
			fmt.Fprint(w, `{"values":[
				{"name":"origin/master","value":"origin/master"},
				{"name":"origin/dev","value":"origin/dev"}
			],"errors":[]}`)
		case "/job/team/job/demo/build":
			t.Errorf("git-only job must not fetch build form")
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	// 只读连接也必须能拉取分支列表（fillValueItems 是只读语义的 POST）。
	client := newTestClient(t, server.URL, true)
	parameters, err := client.GetParameterOptions(context.Background(), "team/demo", nil)
	if err != nil {
		t.Fatalf("GetParameterOptions() error = %v", err)
	}
	if len(parameters) != 1 {
		t.Fatalf("parameters = %d, want 1", len(parameters))
	}
	branch := parameters[0]
	if !branch.GitOption || branch.OptionsError != "" {
		t.Errorf("branch = %+v", branch)
	}
	if got := strings.Join(branch.Choices, ","); got != "origin/master,origin/dev" {
		t.Errorf("choices = %q, want origin/master,origin/dev", got)
	}

	if _, err := client.GetParameterOptions(context.Background(), "team/demo", nil); err != nil {
		t.Fatalf("second GetParameterOptions() error = %v", err)
	}
	if fillCalls.Load() != 1 {
		t.Errorf("fillValueItems calls = %d, want 1 (cached)", fillCalls.Load())
	}
	if crumbCalls.Load() > 1 {
		t.Errorf("crumb calls = %d, want cached crumb", crumbCalls.Load())
	}
}

func TestGetParameterOptionsGitErrorsFallback(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{
			name:    "plugin errors",
			status:  http.StatusOK,
			body:    `{"values":[{"name":"*/master","value":"*/master"}],"errors":["No repository configured"]}`,
			wantErr: "No repository configured",
		},
		{
			name:    "http forbidden",
			status:  http.StatusForbidden,
			body:    "forbidden",
			wantErr: "403",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var fillCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/job/demo/api/json":
					fmt.Fprint(w, `{"name":"demo","fullName":"demo","property":[{"parameterDefinitions":[
						{"name":"Branch","type":"GitParameterDefinition","_class":"`+gitParameterClass+`","defaultParameterValue":{"value":"*/master"}}
					]}]}`)
				case r.URL.Path == "/crumbIssuer/api/json":
					fmt.Fprint(w, `{"crumb":"crumb-1","crumbRequestField":"Jenkins-Crumb"}`)
				case strings.HasSuffix(r.URL.Path, "/fillValueItems"):
					fillCalls.Add(1)
					w.WriteHeader(test.status)
					fmt.Fprint(w, test.body)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			client := newTestClient(t, server.URL, true)
			parameters, err := client.GetParameterOptions(context.Background(), "demo", nil)
			if err != nil {
				t.Fatalf("GetParameterOptions() error = %v, want per-parameter fallback", err)
			}
			if len(parameters) != 1 {
				t.Fatalf("parameters = %d, want 1", len(parameters))
			}
			branch := parameters[0]
			if !branch.GitOption || len(branch.Choices) != 0 {
				t.Errorf("branch = %+v, want git option without choices", branch)
			}
			if !strings.Contains(branch.OptionsError, test.wantErr) {
				t.Errorf("optionsError = %q, want contains %q", branch.OptionsError, test.wantErr)
			}
			// 失败结果不缓存，下次打开弹窗应重新尝试。
			if _, err := client.GetParameterOptions(context.Background(), "demo", nil); err != nil {
				t.Fatalf("second GetParameterOptions() error = %v", err)
			}
			if fillCalls.Load() != 2 {
				t.Errorf("fillValueItems calls = %d, want 2 (failures not cached)", fillCalls.Load())
			}
		})
	}
}

const testGitMixedForm = `<!doctype html><html><body><form>
<div class="active-choice"><input name="name" value="ENV"><select name="value"><option value="dev">dev</option><option value="prod">prod</option></select></div>
<span class="cascade-choice-parameter-data-holder" data-name="ENV" data-proxy-name="cascadeChoiceParameter_env" data-referenced-parameters=""></span>
<script src="/$stapler/bound/script/$stapler/bound/33333333-3333-4333-8333-333333333333?var=cascadeChoiceParameter_env&amp;methods=doUpdate,getChoicesForUI"></script>
</form></body></html>`

func TestGetParameterOptionsMixedGitAndActiveChoice(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/demo/api/json":
			fmt.Fprint(w, `{"name":"demo","fullName":"demo","property":[{"parameterDefinitions":[
				{"name":"ENV","type":"CascadeChoiceParameter","_class":"org.biouno.unochoice.CascadeChoiceParameter","defaultParameterValue":{"value":"dev"}},
				{"name":"Branch","type":"GitParameterDefinition","_class":"`+gitParameterClass+`","defaultParameterValue":{"value":"*/master"}}
			]}]}`)
		case "/job/demo/build":
			// 表单页 GET 在 Jenkins 2.529 返回 405，但仍带参数表单。
			w.WriteHeader(http.StatusMethodNotAllowed)
			fmt.Fprint(w, testGitMixedForm)
		case "/crumbIssuer/api/json":
			fmt.Fprint(w, `{"crumb":"crumb-1","crumbRequestField":"Jenkins-Crumb"}`)
		case "/job/demo/descriptorByName/" + gitParameterClass + "/fillValueItems":
			fmt.Fprint(w, `{"values":[{"name":"origin/master","value":"origin/master"}],"errors":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	parameters, err := newTestClient(t, server.URL, true).GetParameterOptions(context.Background(), "demo", nil)
	if err != nil {
		t.Fatalf("GetParameterOptions() error = %v", err)
	}
	if len(parameters) != 2 {
		t.Fatalf("parameters = %d, want 2", len(parameters))
	}
	if got := strings.Join(parameters[0].Choices, ","); got != "dev,prod" {
		t.Errorf("ENV choices = %q, want dev,prod", got)
	}
	if got := strings.Join(parameters[1].Choices, ","); got != "origin/master" {
		t.Errorf("Branch choices = %q, want origin/master", got)
	}
}
