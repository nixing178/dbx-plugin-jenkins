package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

// lastCreateItemBody / lastViewSaveBody 记录 fake server 最近一次收到的写请求体，
// 供 create_job 参数生成与 add_job_to_view 的断言使用（包内用例串行执行）。
var (
	lastCreateItemBody     string
	lastViewSaveBody       string
	lastJobConfigSaveBody  string
)

const listViewMCPFixture = `<?xml version='1.1' encoding='UTF-8'?>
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

// scheduleAdminScript 是 schedule-admin 的 Groovy 原文（XML 解码一次后的期望值）；
// 其中 &lt;tag&gt; 用于钉住「实体只解一层」（XML 里是 &amp;lt;）。
const scheduleAdminScript = `pipeline {
  agent any
  stages {
    stage('部署') {
      steps {
        echo "是否跳过编译过程:✅勾选跳过"
        sh "echo x &lt;tag&gt;"
      }
    }
  }
  post {
    always {
      echo "def getGitChangeLog()"
    }
  }
}
`

const scheduleAdminScriptXML = `pipeline {
  agent any
  stages {
    stage(&apos;部署&apos;) {
      steps {
        echo &quot;是否跳过编译过程:✅勾选跳过&quot;
        sh &quot;echo x &amp;lt;tag&amp;gt;&quot;
      }
    }
  }
  post {
    always {
      echo &quot;def getGitChangeLog()&quot;
    }
  }
}
`

// scheduleAdminConfigXML 模拟真实 config.xml：含中文（多字节）、多行标签与实体噪声。
const scheduleAdminConfigXML = `<?xml version='1.1' encoding='UTF-8'?>
<flow-definition>
  <description>调度管理后台admin服务</description>
  <properties>
    <hudson.model.ParametersDefinitionProperty>
      <parameterDefinitions>
        <hudson.model.StringParameterDefinition>
          <name>MODULE_NAME</name>
          <description>模块名称</description>
          <defaultValue>schedule-admin</defaultValue>
        </hudson.model.StringParameterDefinition>
        <hudson.model.ChoiceParameterDefinition>
          <name>SKIP_CODE_CHECKOUT</name>
          <description>是否跳过编译过程:✅勾选跳过</description>
          <choices class="java.util.Arrays$ArrayList">
            <a class="string-array">
              <string>true</string>
              <string>false</string>
            </a>
          </choices>
        </hudson.model.ChoiceParameterDefinition>
      </parameterDefinitions>
    </hudson.model.ParametersDefinitionProperty>
  </properties>
  <definition class="org.jenkinsci.plugins.workflow.cps.CpsFlowDefinition">
    <script>` + scheduleAdminScriptXML + `</script>
    <sandbox>true</sandbox>
  </definition>
</flow-definition>`

func fakeJenkinsMCP(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()

	mux.HandleFunc("/whoAmI/api/json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Jenkins", "2.440.3")
		fmt.Fprint(w, `{"name":"alice","authenticated":true}`)
	})
	mux.HandleFunc("/crumbIssuer/api/json", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.HandleFunc("/api/json", func(w http.ResponseWriter, r *http.Request) {
		tree := r.URL.Query().Get("tree")
		if strings.HasPrefix(tree, "jobs") {
			fmt.Fprint(w, `{"jobs":[
				{"_class":"com.cloudbees.hudson.plugins.folder.Folder","name":"team","fullName":"team","color":"blue"},
				{"_class":"hudson.model.FreeStyleProject","name":"demo","fullName":"demo","color":"red","lastBuild":{"number":3,"result":"FAILURE","building":false}}
			]}`)
			return
		}
		fmt.Fprint(w, `{"mode":"NORMAL","nodeDescription":"master","numExecutors":4,"quietingDown":false}`)
	})
	mux.HandleFunc("/job/team/job/demo/api/json", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Query().Get("tree"), "builds[") {
			fmt.Fprint(w, `{"builds":[{"number":12,"result":"SUCCESS","building":false,"timestamp":1700000000000,"duration":1000,"displayName":"#12","actions":[{"causes":[{"shortDescription":"Started by user Alice"}]}]}]}`)
			return
		}
		fmt.Fprint(w, `{"name":"demo","fullName":"team/demo","description":"Build demo","color":"blue","buildable":true,
			"lastBuild":{"number":12,"result":"SUCCESS","building":false},
			"property":[{"parameterDefinitions":[{"name":"BRANCH","type":"StringParameterDefinition","defaultParameterValue":{"value":"main"}}]}]}`)
	})
	mux.HandleFunc("/job/team/job/demo/12/api/json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"number":12,"result":"SUCCESS","building":false,"timestamp":1700000000000,"duration":1000,
			"actions":[{"causes":[{"shortDescription":"Started by user Alice"}]}],
			"changeSet":{"items":[{"commitId":"abc","msg":"fix bug","author":{"fullName":"Bob"}}]}}`)
	})
	mux.HandleFunc("/job/team/job/demo/12/logText/progressiveText", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Text-Size", "6")
		w.Header().Set("X-More-Data", "true")
		fmt.Fprint(w, "hello\n")
	})
	triggerHandler := func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("BRANCH") != "main" {
			t.Errorf("BRANCH = %q, want main", r.Form.Get("BRANCH"))
		}
		w.Header().Set("Location", "/queue/item/42/")
		w.WriteHeader(http.StatusCreated)
	}
	mux.HandleFunc("/job/team/job/demo/build", triggerHandler)
	mux.HandleFunc("/job/team/job/demo/buildWithParameters", triggerHandler)
	mux.HandleFunc("/job/team/job/demo/12/stop", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	createHandler := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") == "" {
			http.Error(w, "name is required", http.StatusBadRequest)
			return
		}
		body, _ := io.ReadAll(r.Body)
		lastCreateItemBody = string(body)
		w.WriteHeader(http.StatusOK)
	}
	mux.HandleFunc("/createItem", createHandler)
	mux.HandleFunc("/job/team/createItem", createHandler)
	mux.HandleFunc("/job/team/job/demo/config.xml", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<?xml version='1.1' encoding='UTF-8'?>
<flow-definition>
  <description>Build demo</description>
  <definition class="org.jenkinsci.plugins.workflow.cps.CpsFlowDefinition">
    <script>pipeline { agent any; parameters { string(name: 'BRANCH', defaultValue: 'main') } }</script>
    <sandbox>true</sandbox>
  </definition>
</flow-definition>`)
	})
	mux.HandleFunc("/job/schedule-admin/config.xml", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, scheduleAdminConfigXML)
	})
	mux.HandleFunc("/job/freestyle-demo/config.xml", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<?xml version='1.1' encoding='UTF-8'?>
<project>
  <description>freestyle demo</description>
  <properties/>
</project>`)
	})
	// schedule-admin-new 是有状态桩：POST config.xml 后 GET 返回刚写入的内容，
	// 用于验证 update_job_config 写回后的 get_job_script 回读一致性。
	currentNewConfig := scheduleAdminConfigXML
	mux.HandleFunc("/job/schedule-admin-new/config.xml", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			lastJobConfigSaveBody = string(body)
			currentNewConfig = string(body)
			w.WriteHeader(http.StatusOK)
			return
		}
		fmt.Fprint(w, currentNewConfig)
	})
	mux.HandleFunc("/job/schedule-admin-new/doDelete", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	viewHandler := func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			lastViewSaveBody = string(body)
			w.WriteHeader(http.StatusOK)
			return
		}
		fmt.Fprint(w, listViewMCPFixture)
	}
	mux.HandleFunc("/view/Builds/config.xml", viewHandler)
	mux.HandleFunc("/queue/api/json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"items":[{"id":42,"task":{"name":"team/demo"},"why":"Waiting for next available executor","stuck":false,"blocked":false,"inQueueSince":1700000000000}]}`)
	})
	mux.HandleFunc("/queue/cancelItem", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/computer/api/json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"computer":[{"displayName":"Built-In Node","offline":false,"numExecutors":4,"idle":false,"assignedLabels":[{"name":"built-in"}],"executors":[{"idle":false},{"idle":false},{"idle":true},{"idle":true}]}]}`)
	})

	return httptest.NewServer(mux)
}

type mcpToolList struct {
	Tools []struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		InputSchema map[string]any `json:"inputSchema"`
		Annotations map[string]any `json:"annotations"`
	} `json:"tools"`
}

type mcpCallResult struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	IsError bool `json:"isError"`
}

func handleMCP(t *testing.T, service *Service, method string, payload any) any {
	t.Helper()
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	result, rpcErr := service.Handle(context.Background(), method, encoded)
	if rpcErr != nil {
		t.Fatalf("%s error = %+v", method, rpcErr)
	}
	return result
}

func TestMCPToolsReadOnly(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, true)

	result := handleMCP(t, service, "mcp/tools", map[string]any{"connectionId": "conn-1"})
	list := decodeResult[mcpToolList](t, result)
	if len(list.Tools) != 9 {
		t.Fatalf("tools = %d, want 9 read-only tools", len(list.Tools))
	}
	names := map[string]bool{}
	for _, tool := range list.Tools {
		names[tool.Name] = true
		if tool.Description == "" || tool.InputSchema == nil {
			t.Errorf("tool %q missing description or schema", tool.Name)
		}
		if tool.Annotations["readOnlyHint"] != true {
			t.Errorf("tool %q readOnlyHint = %v, want true", tool.Name, tool.Annotations["readOnlyHint"])
		}
	}
	for _, write := range []string{"trigger_build", "stop_build", "cancel_queue_item", "create_job"} {
		if names[write] {
			t.Errorf("read-only tool list contains write tool %q", write)
		}
	}
}

func TestMCPToolsWritable(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, false)

	result := handleMCP(t, service, "mcp/tools", map[string]any{"connectionId": "conn-1"})
	list := decodeResult[mcpToolList](t, result)
	if len(list.Tools) != 16 {
		t.Fatalf("tools = %d, want 16", len(list.Tools))
	}
	for _, tool := range list.Tools {
		switch tool.Name {
		case "trigger_build", "create_job":
			if tool.Annotations["readOnlyHint"] != false {
				t.Errorf("%s readOnlyHint = %v, want false", tool.Name, tool.Annotations["readOnlyHint"])
			}
		case "stop_build", "cancel_queue_item":
			if tool.Annotations["destructiveHint"] != true {
				t.Errorf("%s destructiveHint = %v, want true", tool.Name, tool.Annotations["destructiveHint"])
			}
		}
	}
}

func TestMCPToolSchemasDeclareHostConnection(t *testing.T) {
	result := handleMCP(t, NewService(), "mcp/tools", map[string]any{})
	list := decodeResult[mcpToolList](t, result)
	for _, tool := range list.Tools {
		properties, _ := tool.InputSchema["properties"].(map[string]any)
		connection, _ := properties["connectionId"].(map[string]any)
		if connection["type"] != "string" {
			t.Errorf("tool %q connectionId schema = %v, want a host-bound string", tool.Name, connection)
		}
		if tool.Name == "trigger_build" {
			params, _ := properties["params"].(map[string]any)
			paramProperties, ok := params["properties"].(map[string]any)
			if _, hasConnection := paramProperties["connectionId"]; !ok || hasConnection {
				t.Errorf("trigger_build params properties = %v, want an object without a host connection property", paramProperties)
			}
		}
		if tool.Name == "create_job" {
			kind, _ := properties["kind"].(map[string]any)
			enum, _ := kind["enum"].([]any)
			if len(enum) != 2 || enum[0] != "freestyle" || enum[1] != "pipeline" {
				t.Errorf("create_job kind enum = %v, want [freestyle pipeline]", enum)
			}
			if _, hasScript := properties["script"]; !hasScript {
				t.Error("create_job schema missing script property")
			}
			if params, ok := properties["params"].(map[string]any); !ok || params["type"] != "array" {
				t.Errorf("create_job params schema = %v, want an array", params)
			}
		}
		if tool.Name == "get_job_config" || tool.Name == "get_job_script" {
			for _, key := range []string{"start", "maxChars"} {
				if _, has := properties[key]; !has {
					t.Errorf("%s schema missing %s property", tool.Name, key)
				}
			}
		}
		if tool.Name == "update_job_config" {
			for _, key := range []string{"job", "script", "description"} {
				if _, has := properties[key]; !has {
					t.Errorf("update_job_config schema missing %s property", key)
				}
			}
		}
		if tool.Name == "delete_job" {
			if _, has := properties["job"]; !has {
				t.Error("delete_job schema missing job property")
			}
		}
	}
}

func TestMCPCallListJobs(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, true)

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "list_jobs",
		"arguments":    map[string]any{"filter": "team"},
	})
	call := decodeResult[mcpCallResult](t, result)
	if call.IsError {
		t.Fatalf("call error = %+v", call)
	}
	if len(call.Content) == 0 || !strings.Contains(call.Content[0].Text, `"name":"team"`) {
		t.Errorf("content = %+v, want team folder", call.Content)
	}
	if strings.Contains(call.Content[0].Text, `"name":"demo"`) {
		t.Errorf("filter did not remove the demo job: %+v", call.Content[0].Text)
	}
}

func TestMCPCallGetJobAndBuild(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, true)
	ctx := context.Background()

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "get_job",
		"arguments":    map[string]any{"job": "team/demo"},
	})
	job := decodeResult[mcpCallResult](t, result)
	if job.IsError || !strings.Contains(job.Content[0].Text, "BRANCH") {
		t.Errorf("job result = %+v, want BRANCH parameter", job)
	}

	result = handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "get_build",
		"arguments":    map[string]any{"job": "team/demo", "number": 12},
	})
	build := decodeResult[mcpCallResult](t, result)
	if build.IsError || !strings.Contains(build.Content[0].Text, "abc") {
		t.Errorf("build result = %+v, want commit abc", build)
	}

	if _, rpcErr := service.Handle(ctx, "mcp/call", json.RawMessage(`{"connectionId":"conn-1","tool":"list_builds","arguments":{"job":"team/demo"}}`)); rpcErr != nil {
		t.Fatalf("list_builds error = %+v", rpcErr)
	}
}

func TestMCPCallConsole(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, true)

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "get_console_log",
		"arguments":    map[string]any{"job": "team/demo", "number": 12, "start": 0},
	})
	call := decodeResult[mcpCallResult](t, result)
	if call.IsError || len(call.Content) != 2 {
		t.Fatalf("console result = %+v, want two content blocks", call)
	}
	if call.Content[0].Text != "hello\n" {
		t.Errorf("log = %q, want hello", call.Content[0].Text)
	}
	if !strings.Contains(call.Content[1].Text, `"nextStart":6`) {
		t.Errorf("meta = %q, want nextStart 6", call.Content[1].Text)
	}
}

func TestMCPCallTriggerReadOnly(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, true)

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "trigger_build",
		"arguments":    map[string]any{"job": "team/demo"},
	})
	call := decodeResult[mcpCallResult](t, result)
	if !call.IsError || !strings.Contains(call.Content[0].Text, "read_only") {
		t.Fatalf("result = %+v, want read_only error", call)
	}
}

func TestMCPCallTriggerAndCancel(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, false)

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "trigger_build",
		"arguments":    map[string]any{"job": "team/demo", "params": map[string]any{"BRANCH": "main"}},
	})
	call := decodeResult[mcpCallResult](t, result)
	if call.IsError || !strings.Contains(call.Content[0].Text, `"queueId":42`) {
		t.Fatalf("trigger result = %+v, want queueId 42", call)
	}

	for _, test := range []struct {
		tool      string
		arguments map[string]any
	}{
		{tool: "stop_build", arguments: map[string]any{"job": "team/demo", "number": 12}},
		{tool: "cancel_queue_item", arguments: map[string]any{"id": 42}},
	} {
		result := handleMCP(t, service, "mcp/call", map[string]any{
			"connectionId": "conn-1",
			"tool":         test.tool,
			"arguments":    test.arguments,
		})
		call := decodeResult[mcpCallResult](t, result)
		if call.IsError {
			t.Errorf("%s result = %+v, want success", test.tool, call)
		}
	}
}

func TestMCPCallWithLifecycle(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()

	var lifecycle map[string]any
	if err := json.Unmarshal(lifecyclePayload(t, server.URL, "token", "api_token", "", true), &lifecycle); err != nil {
		t.Fatalf("unmarshal lifecycle error = %v", err)
	}
	delete(lifecycle, "connectionId")

	service := NewService()
	result := handleMCP(t, service, "mcp/call", map[string]any{
		"tool":      "list_jobs",
		"arguments": map[string]any{},
		"lifecycle": lifecycle,
	})
	call := decodeResult[mcpCallResult](t, result)
	if call.IsError || !strings.Contains(call.Content[0].Text, `"name":"team"`) {
		t.Fatalf("lifecycle call = %+v, want jobs", call)
	}
}

func TestMCPCallUnknownTool(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, true)

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "nope",
		"arguments":    map[string]any{},
	})
	call := decodeResult[mcpCallResult](t, result)
	if !call.IsError || !strings.Contains(call.Content[0].Text, "unknown tool") {
		t.Fatalf("result = %+v, want unknown tool error", call)
	}
}

// TestMCPToolsWithLifecycle 钉住外部 MCP 的发现路径：
// dbx-mcp 转发时连接未必在 DBX 里打开，此时只带 lifecycle 也要能列出工具，
// 否则外部客户端看到的是空工具面。
func TestMCPToolsWithLifecycle(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := NewService()

	for _, test := range []struct {
		name     string
		readOnly bool
		want     int
	}{
		{name: "writable", readOnly: false, want: 16},
		{name: "read_only", readOnly: true, want: 9},
	} {
		t.Run(test.name, func(t *testing.T) {
			var lifecycle map[string]any
			payload := lifecyclePayload(t, server.URL, "token", "api_token", "", test.readOnly)
			if err := json.Unmarshal(payload, &lifecycle); err != nil {
				t.Fatalf("unmarshal lifecycle error = %v", err)
			}
			delete(lifecycle, "connectionId")

			result := handleMCP(t, service, "mcp/tools", map[string]any{"lifecycle": lifecycle})
			list := decodeResult[mcpToolList](t, result)
			if len(list.Tools) != test.want {
				t.Fatalf("tools = %d, want %d discovered via lifecycle", len(list.Tools), test.want)
			}
		})
	}
}

// TestMCPToolsWithoutContext 钉住宿主 MCP 能力页的静态发现路径。
// 设置页做工具发现时既没有打开连接、也不下发 lifecycle（真机返回
// “工具发现失败: invalid_params: missing connectionId”），此时应返回完整工具面，
// 读写能力交给 manifest 的 access 声明与运行期只读拦截决定。
func TestMCPToolsWithoutContext(t *testing.T) {
	service := NewService()
	ctx := context.Background()

	for _, raw := range []json.RawMessage{nil, json.RawMessage(`{}`), json.RawMessage(`{"connectionId":""}`)} {
		result, rpcErr := service.Handle(ctx, "mcp/tools", raw)
		if rpcErr != nil {
			t.Fatalf("mcp/tools(%s) error = %+v, want static tool list", raw, rpcErr)
		}
		list := decodeResult[mcpToolList](t, result)
		if len(list.Tools) != 16 {
			t.Fatalf("mcp/tools(%s) tools = %d, want 16", raw, len(list.Tools))
		}
		names := map[string]bool{}
		for _, tool := range list.Tools {
			names[tool.Name] = true
		}
		for _, want := range []string{"list_jobs", "get_job_config", "get_job_script", "trigger_build", "stop_build", "create_job", "update_job_config", "delete_job", "add_job_to_view"} {
			if !names[want] {
				t.Errorf("mcp/tools(%s) missing tool %q in static list", raw, want)
			}
		}
	}
}

// TestMCPCallCreateJob 钉住外部 MCP 创建任务的主路径：
// 根目录 freestyle 与文件夹内 pipeline，均复用 CreateJob 的名称校验与 XML 生成。
func TestMCPCallCreateJob(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, false)

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "create_job",
		"arguments":    map[string]any{"name": "demo", "description": "created via MCP"},
	})
	call := decodeResult[mcpCallResult](t, result)
	if call.IsError || !strings.Contains(call.Content[0].Text, `"fullName":"demo"`) {
		t.Fatalf("create_job result = %+v, want fullName demo", call)
	}

	result = handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "create_job",
		"arguments": map[string]any{
			"folder": "team",
			"name":   "pipe",
			"kind":   "pipeline",
			"script": "pipeline { agent any }",
		},
	})
	call = decodeResult[mcpCallResult](t, result)
	if call.IsError || !strings.Contains(call.Content[0].Text, `"fullName":"team/pipe"`) {
		t.Fatalf("create_job result = %+v, want fullName team/pipe", call)
	}
}

// TestMCPCallCreateJobRejectsPipelineWithoutScript MCP 层先拦下空 script，
// 避免 AI 客户端在 Jenkins 上创建出空流水线。
func TestMCPCallCreateJobRejectsPipelineWithoutScript(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, false)

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "create_job",
		"arguments":    map[string]any{"name": "pipe", "kind": "pipeline"},
	})
	call := decodeResult[mcpCallResult](t, result)
	if !call.IsError || !strings.Contains(call.Content[0].Text, "invalid_params") {
		t.Fatalf("create_job result = %+v, want invalid_params for missing pipeline script", call)
	}
}

// TestMCPCallCreateJobReadOnly 只读连接下创建任务必须被运行期拦截。
func TestMCPCallCreateJobReadOnly(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, true)

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "create_job",
		"arguments":    map[string]any{"name": "demo"},
	})
	call := decodeResult[mcpCallResult](t, result)
	if !call.IsError || !strings.Contains(call.Content[0].Text, "read_only") {
		t.Fatalf("create_job result = %+v, want read_only error", call)
	}
}

// TestMCPCallGetJobConfig 钉住「参考已有任务」的关键读路径：
// config.xml 原文包含 pipeline 脚本与参数定义，外部 AI 才能照抄配置再创建。
func TestMCPCallGetJobConfig(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, true)

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "get_job_config",
		"arguments":    map[string]any{"job": "team/demo"},
	})
	call := decodeResult[mcpCallResult](t, result)
	if call.IsError {
		t.Fatalf("get_job_config result = %+v", call)
	}
	if !strings.Contains(call.Content[0].Text, "<flow-definition>") ||
		!strings.Contains(call.Content[0].Text, "BRANCH") {
		t.Errorf("config = %+v, want raw XML with script and parameters", call.Content)
	}
}

// TestMCPCallCreateJobFreestyleWithParams freestyle 创建必须把参数定义写进 config.xml。
func TestMCPCallCreateJobFreestyleWithParams(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, false)

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "create_job",
		"arguments": map[string]any{
			"name": "demo",
			"params": []any{
				map[string]any{"name": "BRANCH", "type": "string", "default": "main", "description": "build branch"},
				map[string]any{"name": "SKIP_BUILD", "type": "bool", "default": "true"},
				map[string]any{"name": "ENV", "type": "choice", "choices": []any{"test", "prod"}},
			},
		},
	})
	call := decodeResult[mcpCallResult](t, result)
	if call.IsError || !strings.Contains(call.Content[0].Text, `"fullName":"demo"`) {
		t.Fatalf("create_job result = %+v, want success", call)
	}
	for _, want := range []string{
		"hudson.model.ParametersDefinitionProperty",
		"<name>BRANCH</name>",
		"<defaultValue>main</defaultValue>",
		"hudson.model.BooleanParameterDefinition",
		"hudson.model.ChoiceParameterDefinition",
		"<string>test</string>",
	} {
		if !strings.Contains(lastCreateItemBody, want) {
			t.Errorf("created config missing %s: %s", want, lastCreateItemBody)
		}
	}
}

// TestMCPCallCreateJobPipelineRejectsParams pipeline 的参数必须写在脚本里，
// params 与 script 同时出现时直接拒绝，避免 AI 以为参数被静默收下。
func TestMCPCallCreateJobPipelineRejectsParams(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, false)

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "create_job",
		"arguments": map[string]any{
			"name":   "pipe",
			"kind":   "pipeline",
			"script": "pipeline { agent any }",
			"params": []any{map[string]any{"name": "BRANCH"}},
		},
	})
	call := decodeResult[mcpCallResult](t, result)
	if !call.IsError || !strings.Contains(call.Content[0].Text, "invalid_params") {
		t.Fatalf("create_job result = %+v, want invalid_params", call)
	}
}

// TestMCPCallAddJobToView 创建任务后把它挂进视图；重复添加是 no-op。
func TestMCPCallAddJobToView(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, false)

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "add_job_to_view",
		"arguments":    map[string]any{"view": "Builds", "job": "team/api"},
	})
	call := decodeResult[mcpCallResult](t, result)
	if call.IsError || !strings.Contains(call.Content[0].Text, `"added":true`) {
		t.Fatalf("add_job_to_view result = %+v, want added true", call)
	}
	if !strings.Contains(lastViewSaveBody, "<string>team/api</string>") {
		t.Errorf("saved view config missing appended job: %s", lastViewSaveBody)
	}

	result = handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "add_job_to_view",
		"arguments":    map[string]any{"view": "Builds", "job": "demo"},
	})
	call = decodeResult[mcpCallResult](t, result)
	if call.IsError || !strings.Contains(call.Content[0].Text, `"added":false`) {
		t.Fatalf("add_job_to_view result = %+v, want added false for existing job", call)
	}
}

// TestMCPCallAddJobToViewReadOnly 只读连接下入视图必须被运行期拦截。
func TestMCPCallAddJobToViewReadOnly(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, true)

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "add_job_to_view",
		"arguments":    map[string]any{"view": "Builds", "job": "team/api"},
	})
	call := decodeResult[mcpCallResult](t, result)
	if !call.IsError || !strings.Contains(call.Content[0].Text, "read_only") {
		t.Fatalf("add_job_to_view result = %+v, want read_only error", call)
	}
}

// parsePagedResult 拆出首行 META 头与正文，并校验头部格式。
func parsePagedResult(t *testing.T, result any, header string) (map[string]any, string) {
	t.Helper()
	call := decodeResult[mcpCallResult](t, result)
	if call.IsError || len(call.Content) == 0 {
		t.Fatalf("paged call result = %+v, want success", call)
	}
	line, body, ok := strings.Cut(call.Content[0].Text, "\n")
	if !ok || !strings.HasPrefix(line, header) {
		t.Fatalf("first line = %q, want %q header followed by body", line, header)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(line, header)), &meta); err != nil {
		t.Fatalf("meta %q is not valid JSON: %v", line, err)
	}
	return meta, body
}

// TestPaginateTextBoundaries 钉住字符切片与换行落点的边界语义。
func TestPaginateTextBoundaries(t *testing.T) {
	for _, test := range []struct {
		name      string
		text      string
		start     int
		maxChars  int
		wantBody  string
		wantStart int
		wantEnd   int
		wantNext  int // -1 表示 nextStart 为 null
	}{
		{name: "newline preferred", text: "aaaaaa\nbbbbbbbb", start: 0, maxChars: 8, wantBody: "aaaaaa\n", wantStart: 0, wantEnd: 7, wantNext: 7},
		{name: "newline exactly at half accepted", text: "aaaa\nbbbbbbbb", start: 0, maxChars: 8, wantBody: "aaaa\n", wantStart: 0, wantEnd: 5, wantNext: 5},
		{name: "newline too early hard cut", text: "a\nbbbbbbbbbb", start: 0, maxChars: 8, wantBody: "a\nbbbbbb", wantStart: 0, wantEnd: 8, wantNext: 8},
		{name: "no newline hard cut", text: "0123456789", start: 0, maxChars: 4, wantBody: "0123", wantStart: 0, wantEnd: 4, wantNext: 4},
		{name: "start equals total", text: "abc", start: 3, maxChars: 10, wantBody: "", wantStart: 3, wantEnd: 3, wantNext: -1},
		{name: "start out of range", text: "abc", start: 100, maxChars: 10, wantBody: "", wantStart: 3, wantEnd: 3, wantNext: -1},
		{name: "negative start clamped", text: "abcdef", start: -5, maxChars: 10, wantBody: "abcdef", wantStart: 0, wantEnd: 6, wantNext: -1},
		{name: "tiny maxChars on chinese", text: "中文测试", start: 0, maxChars: 1, wantBody: "中", wantStart: 0, wantEnd: 1, wantNext: 1},
		{name: "cross multi-byte boundary", text: "中文测试", start: 1, maxChars: 2, wantBody: "文测", wantStart: 1, wantEnd: 3, wantNext: 3},
		{name: "zero maxChars uses default", text: strings.Repeat("a", 9000), start: 0, maxChars: 0, wantBody: strings.Repeat("a", 8000), wantStart: 0, wantEnd: 8000, wantNext: 8000},
		{name: "negative maxChars uses default", text: strings.Repeat("a", 10), start: 0, maxChars: -1, wantBody: "aaaaaaaaaa", wantStart: 0, wantEnd: 10, wantNext: -1},
		{name: "maxChars capped at 16000", text: strings.Repeat("a", 20000), start: 0, maxChars: 50000, wantBody: strings.Repeat("a", 16000), wantStart: 0, wantEnd: 16000, wantNext: 16000},
	} {
		t.Run(test.name, func(t *testing.T) {
			page := paginateText(test.text, test.start, test.maxChars)
			if page.Body != test.wantBody {
				t.Errorf("body = %q, want %q", page.Body, test.wantBody)
			}
			if page.Total != len([]rune(test.text)) {
				t.Errorf("total = %d, want %d", page.Total, len([]rune(test.text)))
			}
			if page.Start != test.wantStart || page.End != test.wantEnd {
				t.Errorf("start/end = %d/%d, want %d/%d", page.Start, page.End, test.wantStart, test.wantEnd)
			}
			if !utf8.ValidString(page.Body) {
				t.Errorf("body is not valid UTF-8: %q", page.Body)
			}
			if test.wantNext < 0 {
				if page.NextStart != nil {
					t.Errorf("nextStart = %d, want nil", *page.NextStart)
				}
				if page.Truncated {
					t.Error("truncated = true, want false")
				}
				return
			}
			if page.NextStart == nil || *page.NextStart != test.wantNext {
				t.Errorf("nextStart = %v, want %d", page.NextStart, test.wantNext)
			}
			if !page.Truncated {
				t.Error("truncated = false, want true")
			}
		})
	}
}

// TestMCPCallGetJobConfigPagination 钉住分页协议：
// META 首行 + 按字符切片 + nextStart 循环拼接与原始 config.xml 逐字符一致。
func TestMCPCallGetJobConfigPagination(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, true)

	const header = "[CONFIG META] "
	totalRunes := len([]rune(scheduleAdminConfigXML))
	var assembled strings.Builder
	start := 0
	pages := 0
	for {
		result := handleMCP(t, service, "mcp/call", map[string]any{
			"connectionId": "conn-1",
			"tool":         "get_job_config",
			"arguments":    map[string]any{"job": "schedule-admin", "start": start, "maxChars": 200},
		})
		meta, body := parsePagedResult(t, result, header)
		if !utf8.ValidString(body) {
			t.Fatalf("page %d body is not valid UTF-8: %q", pages, body)
		}
		if got := int(meta["totalChars"].(float64)); got != totalRunes {
			t.Fatalf("totalChars = %d, want %d", got, totalRunes)
		}
		if got := int(meta["start"].(float64)); got != start {
			t.Fatalf("start = %d, want %d", got, start)
		}
		if got, want := int(meta["end"].(float64)), start+len([]rune(body)); got != want {
			t.Fatalf("end = %d, want start+len(body) = %d", got, want)
		}
		next, ok := meta["nextStart"]
		if !ok {
			t.Fatal("meta missing nextStart field")
		}
		if next == nil {
			if meta["truncated"] != false {
				t.Fatalf("final page truncated = %v, want false", meta["truncated"])
			}
		} else {
			if meta["truncated"] != true {
				t.Fatalf("non-final page truncated = %v, want true", meta["truncated"])
			}
			if !strings.HasSuffix(body, "\n") {
				t.Errorf("page %d should cut on a newline boundary: %q", pages, body)
			}
		}
		assembled.WriteString(body)
		pages++
		if next == nil {
			break
		}
		start = int(next.(float64))
		if pages > 100 {
			t.Fatal("pagination did not terminate")
		}
	}
	if pages < 2 {
		t.Fatalf("pages = %d, want multiple pages to exercise pagination", pages)
	}
	if assembled.String() != scheduleAdminConfigXML {
		t.Fatalf("assembled %d chars, want lossless round-trip of %d chars", len([]rune(assembled.String())), totalRunes)
	}
	for _, want := range []string{
		"<flow-definition>",
		"<description>调度管理后台admin服务</description>",
		"MODULE_NAME",
		"SKIP_CODE_CHECKOUT",
		"是否跳过编译过程:✅勾选跳过",
	} {
		if !strings.Contains(assembled.String(), want) {
			t.Errorf("assembled config missing %q", want)
		}
	}
}

// TestMCPCallGetJobScript 钉住脚本提取：XML 解析、实体只解一次、分页拼接无损、只读连接可用。
func TestMCPCallGetJobScript(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, true)

	const header = "[SCRIPT META] "
	totalRunes := len([]rune(scheduleAdminScript))

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "get_job_script",
		"arguments":    map[string]any{"job": "schedule-admin"},
	})
	meta, body := parsePagedResult(t, result, header)
	if got := int(meta["scriptChars"].(float64)); got != totalRunes {
		t.Fatalf("scriptChars = %d, want %d", got, totalRunes)
	}
	if meta["nextStart"] != nil || meta["truncated"] != false {
		t.Fatalf("default page meta = %+v, want whole script in one page", meta)
	}
	if body != scheduleAdminScript {
		t.Fatalf("script mismatch:\n got: %q\nwant: %q", body, scheduleAdminScript)
	}
	if strings.Contains(body, "&quot;") {
		t.Errorf("script still contains &quot; noise")
	}
	if !strings.Contains(body, `sh "echo x &lt;tag&gt;"`) {
		t.Errorf("entities must be unescaped exactly once: %q", body)
	}
	for _, want := range []string{"pipeline {", "stages {", "post {", "def getGitChangeLog()"} {
		if !strings.Contains(body, want) {
			t.Errorf("script missing %q", want)
		}
	}

	var assembled strings.Builder
	start := 0
	for {
		result := handleMCP(t, service, "mcp/call", map[string]any{
			"connectionId": "conn-1",
			"tool":         "get_job_script",
			"arguments":    map[string]any{"job": "schedule-admin", "start": start, "maxChars": 40},
		})
		meta, body := parsePagedResult(t, result, header)
		if !utf8.ValidString(body) {
			t.Fatalf("script page at %d is not valid UTF-8: %q", start, body)
		}
		assembled.WriteString(body)
		if meta["nextStart"] == nil {
			break
		}
		start = int(meta["nextStart"].(float64))
	}
	if assembled.String() != scheduleAdminScript {
		t.Fatalf("assembled script %d chars, want lossless round-trip of %d", len([]rune(assembled.String())), totalRunes)
	}
}

// TestMCPCallGetJobScriptRejectsNonPipeline freestyle 任务没有 <definition>/<script>，明确报错。
func TestMCPCallGetJobScriptRejectsNonPipeline(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, true)

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "get_job_script",
		"arguments":    map[string]any{"job": "freestyle-demo"},
	})
	call := decodeResult[mcpCallResult](t, result)
	if !call.IsError || !strings.Contains(call.Content[0].Text, "invalid_config") ||
		!strings.Contains(call.Content[0].Text, "no pipeline script") {
		t.Fatalf("result = %+v, want invalid_config no pipeline script", call)
	}
}

// TestMCPCallUpdateJobConfigScript 钉住配置更新主路径：
// 只替换 <definition>/<script>，其余节点与 XML 声明原样，实体只转义一次，
// 写回后 get_job_script 回读与源脚本逐字符一致。
func TestMCPCallUpdateJobConfigScript(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, false)

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "update_job_config",
		"arguments": map[string]any{
			"job":    "schedule-admin-new",
			"script": scheduleAdminScript,
		},
	})
	call := decodeResult[mcpCallResult](t, result)
	if call.IsError {
		t.Fatalf("update_job_config result = %+v", call)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(call.Content[0].Text), &payload); err != nil {
		t.Fatalf("result is not JSON: %v", err)
	}
	if payload["updated"] != true || payload["job"] != "schedule-admin-new" {
		t.Errorf("payload = %+v, want updated=true job=schedule-admin-new", payload)
	}
	if got := int(payload["scriptChars"].(float64)); got != len([]rune(scheduleAdminScript)) {
		t.Errorf("scriptChars = %d, want %d", got, len([]rune(scheduleAdminScript)))
	}

	for _, want := range []string{
		"<?xml version='1.1' encoding='UTF-8'?>",
		"<description>调度管理后台admin服务</description>",
		"<name>MODULE_NAME</name>",
		"<hudson.model.ChoiceParameterDefinition>",
		"<sandbox>true</sandbox>",
		"<script>pipeline {",
		`sh "echo x &amp;lt;tag&amp;gt;"`,
		`echo "是否跳过编译过程:✅勾选跳过"`,
	} {
		if !strings.Contains(lastJobConfigSaveBody, want) {
			t.Errorf("saved config missing %q:\n%s", want, lastJobConfigSaveBody)
		}
	}
	if strings.Contains(lastJobConfigSaveBody, "&amp;amp;") {
		t.Errorf("script was double-escaped:\n%s", lastJobConfigSaveBody)
	}
	if strings.Contains(lastJobConfigSaveBody, "&quot;") {
		t.Errorf("old script entities still present:\n%s", lastJobConfigSaveBody)
	}

	updated := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "get_job_script",
		"arguments":    map[string]any{"job": "schedule-admin-new"},
	})
	meta, body := parsePagedResult(t, updated, "[SCRIPT META] ")
	if body != scheduleAdminScript {
		t.Fatalf("round-trip script mismatch:\n got: %q\nwant: %q", body, scheduleAdminScript)
	}
	if got := int(meta["scriptChars"].(float64)); got != len([]rune(scheduleAdminScript)) {
		t.Errorf("get_job_script scriptChars = %d, want %d", got, len([]rune(scheduleAdminScript)))
	}
}

// TestMCPCallUpdateJobConfigDescription 只改描述时脚本必须原样，scriptChars 取当前脚本字符数；
// description 显式传空串用于清空描述。
func TestMCPCallUpdateJobConfigDescription(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, false)

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "update_job_config",
		"arguments": map[string]any{
			"job":         "schedule-admin-new",
			"description": "新的描述",
		},
	})
	call := decodeResult[mcpCallResult](t, result)
	if call.IsError {
		t.Fatalf("update_job_config(description) result = %+v", call)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(call.Content[0].Text), &payload); err != nil {
		t.Fatalf("result is not JSON: %v", err)
	}
	if got := int(payload["scriptChars"].(float64)); got != len([]rune(scheduleAdminScript)) {
		t.Errorf("scriptChars = %d, want current script length %d", got, len([]rune(scheduleAdminScript)))
	}
	if !strings.Contains(lastJobConfigSaveBody, "<description>新的描述</description>") {
		t.Errorf("description not updated:\n%s", lastJobConfigSaveBody)
	}
	if !strings.Contains(lastJobConfigSaveBody, "stage(&apos;部署&apos;)") {
		t.Errorf("description-only update must keep the script untouched:\n%s", lastJobConfigSaveBody)
	}

	result = handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "update_job_config",
		"arguments": map[string]any{
			"job":         "schedule-admin-new",
			"description": "",
		},
	})
	call = decodeResult[mcpCallResult](t, result)
	if call.IsError {
		t.Fatalf("update_job_config(empty description) result = %+v", call)
	}
	if !strings.Contains(lastJobConfigSaveBody, "<description></description>") {
		t.Errorf("empty description should clear it:\n%s", lastJobConfigSaveBody)
	}
}

// TestMCPCallUpdateJobConfigValidation 钉住参数校验与不存在任务的明确错误。
func TestMCPCallUpdateJobConfigValidation(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, false)

	for _, test := range []struct {
		name      string
		arguments map[string]any
		wantText  string
	}{
		{name: "no changes", arguments: map[string]any{"job": "schedule-admin-new"}, wantText: "invalid_params"},
		{name: "blank script", arguments: map[string]any{"job": "schedule-admin-new", "script": "   "}, wantText: "invalid_params"},
		{name: "missing job", arguments: map[string]any{"script": "pipeline {}"}, wantText: "invalid_params"},
		{name: "unknown job", arguments: map[string]any{"job": "no-such-job", "script": "pipeline {}"}, wantText: "not_found"},
		{name: "freestyle with script", arguments: map[string]any{"job": "freestyle-demo", "script": "pipeline {}"}, wantText: "invalid_config"},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := handleMCP(t, service, "mcp/call", map[string]any{
				"connectionId": "conn-1",
				"tool":         "update_job_config",
				"arguments":    test.arguments,
			})
			call := decodeResult[mcpCallResult](t, result)
			if !call.IsError || !strings.Contains(call.Content[0].Text, test.wantText) {
				t.Fatalf("result = %+v, want error containing %q", call, test.wantText)
			}
		})
	}
}

// TestMCPCallDeleteJob 钉住删除路径与不存在任务的明确错误。
func TestMCPCallDeleteJob(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, false)

	result := handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "delete_job",
		"arguments":    map[string]any{"job": "schedule-admin-new"},
	})
	call := decodeResult[mcpCallResult](t, result)
	if call.IsError || !strings.Contains(call.Content[0].Text, `"deleted":true`) {
		t.Fatalf("delete_job result = %+v, want deleted true", call)
	}

	result = handleMCP(t, service, "mcp/call", map[string]any{
		"connectionId": "conn-1",
		"tool":         "delete_job",
		"arguments":    map[string]any{"job": "no-such-job"},
	})
	call = decodeResult[mcpCallResult](t, result)
	if !call.IsError || !strings.Contains(call.Content[0].Text, "not_found") {
		t.Fatalf("delete missing job result = %+v, want not_found", call)
	}
}

// TestMCPCallUpdateAndDeleteReadOnly 只读连接下两个新写工具必须被运行期拦截。
func TestMCPCallUpdateAndDeleteReadOnly(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, true)

	for _, test := range []struct {
		tool      string
		arguments map[string]any
	}{
		{tool: "update_job_config", arguments: map[string]any{"job": "schedule-admin-new", "script": "pipeline {}"}},
		{tool: "delete_job", arguments: map[string]any{"job": "schedule-admin-new"}},
	} {
		result := handleMCP(t, service, "mcp/call", map[string]any{
			"connectionId": "conn-1",
			"tool":         test.tool,
			"arguments":    test.arguments,
		})
		call := decodeResult[mcpCallResult](t, result)
		if !call.IsError || !strings.Contains(call.Content[0].Text, "read_only") {
			t.Fatalf("%s result = %+v, want read_only error", test.tool, call)
		}
	}
}

// TestMCPCallScriptSizeCap 超大脚本必须在 MCP 层被拒绝（2 MiB 上限），避免内存放大。
func TestMCPCallScriptSizeCap(t *testing.T) {
	server := fakeJenkinsMCP(t)
	defer server.Close()
	service := connectM2(t, server, false)

	oversized := strings.Repeat("a", (2<<20)+1)
	for _, test := range []struct {
		tool      string
		arguments map[string]any
	}{
		{tool: "update_job_config", arguments: map[string]any{"job": "schedule-admin-new", "script": oversized}},
		{tool: "create_job", arguments: map[string]any{"name": "pipe", "kind": "pipeline", "script": oversized}},
	} {
		result := handleMCP(t, service, "mcp/call", map[string]any{
			"connectionId": "conn-1",
			"tool":         test.tool,
			"arguments":    test.arguments,
		})
		call := decodeResult[mcpCallResult](t, result)
		if !call.IsError || !strings.Contains(call.Content[0].Text, "invalid_params") {
			t.Fatalf("%s result = %+v, want invalid_params for oversized script", test.tool, call)
		}
		if !strings.Contains(call.Content[0].Text, "too large") && !strings.Contains(call.Content[0].Text, "exceeds") {
			t.Errorf("%s error = %q, want clear size limit message", test.tool, call.Content[0].Text)
		}
	}
}
