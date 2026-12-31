package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nixing178/dbx-plugin-jenkins/internal/jenkins"
)

// MCPTool 是暴露给 DBX 内置 AI / 外部 MCP 的工具定义。
type MCPTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations,omitempty"`
}

// MCPToolList 是 mcp/tools 的返回。
type MCPToolList struct {
	Tools []MCPTool `json:"tools"`
}

// MCPContent 是 CallToolResult 的内容块。
type MCPContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// MCPCallResult 是 mcp/call 的返回。
type MCPCallResult struct {
	Content []MCPContent `json:"content"`
	IsError bool         `json:"isError"`
}

var writeTools = map[string]bool{
	"trigger_build":     true,
	"stop_build":        true,
	"cancel_queue_item": true,
	"create_job":        true,
	"update_job_config": true,
	"delete_job":        true,
	"add_job_to_view":   true,
}

func (s *Service) handleMCPTools(raw json.RawMessage) (any, *Error) {
	var request struct {
		Lifecycle    json.RawMessage `json:"lifecycle"`
		ConnectionID string          `json:"connectionId"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &request); err != nil {
			return nil, invalidParams("invalid mcp/tools parameters")
		}
	}
	hasLifecycle := len(request.Lifecycle) > 0 && string(request.Lifecycle) != "null"
	// 宿主 MCP 能力页做静态发现时既没有打开连接、也不下发 lifecycle；
	// 此时返回完整工具面，读写能力由 manifest 的 access 声明和运行期只读拦截决定。
	if strings.TrimSpace(request.ConnectionID) == "" && !hasLifecycle {
		return MCPToolList{Tools: mcpTools(false)}, nil
	}
	client, rpcErr := s.mcpClient(request.ConnectionID, request.Lifecycle)
	if rpcErr != nil {
		return nil, rpcErr
	}
	tools := mcpTools(client.ReadOnly())
	// lifecycle 客户端只用于发现（外部 MCP 调用时连接未必在 DBX 里打开），不保留连接。
	if hasLifecycle {
		client.CloseIdleConnections()
	}
	return MCPToolList{Tools: tools}, nil
}

func (s *Service) handleMCPCall(ctx context.Context, raw json.RawMessage) (any, *Error) {
	var request struct {
		Tool         string          `json:"tool"`
		Arguments    map[string]any  `json:"arguments"`
		Lifecycle    json.RawMessage `json:"lifecycle"`
		ConnectionID string          `json:"connectionId"`
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		return nil, invalidParams("invalid mcp/call parameters")
	}
	if strings.TrimSpace(request.Tool) == "" {
		return nil, invalidParams("missing tool name")
	}

	client, rpcErr := s.mcpClient(request.ConnectionID, request.Lifecycle)
	if rpcErr != nil {
		return nil, rpcErr
	}
	return callTool(ctx, client, request.Tool, request.Arguments), nil
}

func (s *Service) mcpClient(connectionID string, lifecycle json.RawMessage) (*jenkins.Client, *Error) {
	if len(lifecycle) > 0 && string(lifecycle) != "null" {
		var request LifecycleRequest
		if err := json.Unmarshal(lifecycle, &request); err != nil {
			return nil, invalidParams("invalid lifecycle payload")
		}
		return buildClient(request)
	}
	return s.session(connectionID)
}

func callTool(
	ctx context.Context,
	client *jenkins.Client,
	tool string,
	arguments map[string]any,
) *MCPCallResult {
	if writeTools[tool] && client.ReadOnly() {
		return mcpError("read_only: connection is in read-only mode")
	}

	switch tool {
	case "list_jobs":
		folder := argString(arguments, "folder")
		view := argString(arguments, "view")
		var (
			jobs []jenkins.JobSummary
			err  error
		)
		switch {
		case folder != "":
			jobs, err = client.GetJobs(ctx, folder)
		case view != "":
			jobs, err = client.GetViewJobs(ctx, view)
		default:
			jobs, err = client.GetJobs(ctx, "")
		}
		if err != nil {
			return mcpErrorFrom(err)
		}
		filter := strings.ToLower(argString(arguments, "filter"))
		limit := argInt(arguments, "limit", 50)
		if limit <= 0 {
			limit = 50
		}
		if limit > 200 {
			limit = 200
		}

		result := make([]map[string]any, 0, len(jobs))
		for _, job := range jobs {
			if filter != "" &&
				!strings.Contains(strings.ToLower(job.Name), filter) &&
				!strings.Contains(strings.ToLower(job.FullName), filter) {
				continue
			}
			result = append(result, map[string]any{
				"name":      job.Name,
				"fullName":  job.FullName,
				"status":    job.Status,
				"isFolder":  job.IsFolder,
				"building":  job.Building,
				"lastBuild": job.LastBuild,
			})
			if len(result) >= limit {
				break
			}
		}
		return mcpJSON(map[string]any{"jobs": result})

	case "get_job":
		job, rpcErr := requiredJob(arguments)
		if rpcErr != nil {
			return mcpError(rpcErr.Message)
		}
		detail, err := client.GetJob(ctx, job)
		if err != nil {
			return mcpErrorFrom(err)
		}
		return mcpJSON(detail)

	case "get_job_config":
		job, rpcErr := requiredJob(arguments)
		if rpcErr != nil {
			return mcpError(rpcErr.Message)
		}
		xmlText, err := client.GetJobConfig(ctx, job)
		if err != nil {
			return mcpErrorFrom(err)
		}
		page := paginateText(xmlText, argInt(arguments, "start", 0), argInt(arguments, "maxChars", configPageDefaultChars))
		return pagedTextResult("CONFIG", configPageMeta{
			TotalChars: page.Total,
			Start:      page.Start,
			End:        page.End,
			NextStart:  page.NextStart,
			Truncated:  page.Truncated,
		}, page.Body)

	case "get_job_script":
		job, rpcErr := requiredJob(arguments)
		if rpcErr != nil {
			return mcpError(rpcErr.Message)
		}
		xmlText, err := client.GetJobConfig(ctx, job)
		if err != nil {
			return mcpErrorFrom(err)
		}
		script, err := jenkins.ParseJobScript(xmlText)
		if err != nil {
			return mcpErrorFrom(err)
		}
		page := paginateText(script, argInt(arguments, "start", 0), argInt(arguments, "maxChars", configPageDefaultChars))
		return pagedTextResult("SCRIPT", scriptPageMeta{
			ScriptChars: page.Total,
			Start:       page.Start,
			End:         page.End,
			NextStart:   page.NextStart,
			Truncated:   page.Truncated,
		}, page.Body)

	case "list_builds":
		job, rpcErr := requiredJob(arguments)
		if rpcErr != nil {
			return mcpError(rpcErr.Message)
		}
		builds, err := client.GetBuilds(ctx, job, argInt(arguments, "limit", 20))
		if err != nil {
			return mcpErrorFrom(err)
		}
		return mcpJSON(map[string]any{"builds": builds})

	case "get_build":
		job, rpcErr := requiredJob(arguments)
		if rpcErr != nil {
			return mcpError(rpcErr.Message)
		}
		number := argInt(arguments, "number", 0)
		if number <= 0 {
			return mcpError("invalid_params: missing build number")
		}
		build, err := client.GetBuild(ctx, job, number)
		if err != nil {
			return mcpErrorFrom(err)
		}
		return mcpJSON(build)

	case "get_console_log":
		job, rpcErr := requiredJob(arguments)
		if rpcErr != nil {
			return mcpError(rpcErr.Message)
		}
		number := argInt(arguments, "number", 0)
		if number <= 0 {
			return mcpError("invalid_params: missing build number")
		}
		chunk, err := client.GetConsole(ctx, job, number, int64(argInt(arguments, "start", 0)))
		if err != nil {
			return mcpErrorFrom(err)
		}
		meta, _ := json.Marshal(map[string]any{
			"nextStart": chunk.NextStart,
			"moreData":  chunk.MoreData,
		})
		return &MCPCallResult{
			Content: []MCPContent{
				{Type: "text", Text: chunk.Text},
				{Type: "text", Text: string(meta)},
			},
		}

	case "list_queue":
		items, err := client.GetQueue(ctx)
		if err != nil {
			return mcpErrorFrom(err)
		}
		return mcpJSON(map[string]any{"items": items})

	case "list_nodes":
		nodes, err := client.GetNodes(ctx)
		if err != nil {
			return mcpErrorFrom(err)
		}
		return mcpJSON(map[string]any{"nodes": nodes})

	case "create_job":
		name := strings.TrimSpace(argString(arguments, "name"))
		if name == "" {
			return mcpError("invalid_params: missing job name")
		}
		kind := jenkins.JobKind(strings.TrimSpace(argString(arguments, "kind")))
		if kind == "" {
			kind = jenkins.JobKindFreeStyle
		}
		script := argString(arguments, "script")
		if kind == jenkins.JobKindPipeline && strings.TrimSpace(script) == "" {
			return mcpError("invalid_params: pipeline job requires a script")
		}
		if len(script) > maxScriptBytes {
			return mcpError("invalid_params: script exceeds 2 MiB limit")
		}
		params, rpcErr := jobParamsFromArgs(arguments)
		if rpcErr != nil {
			return mcpError(rpcErr.Message)
		}
		if kind == jenkins.JobKindPipeline && len(params) > 0 {
			return mcpError("invalid_params: pipeline parameters must be defined in the script's parameters block")
		}
		fullName, err := client.CreateJobWithParams(
			ctx,
			argString(arguments, "folder"),
			name,
			kind,
			argString(arguments, "description"),
			script,
			params,
		)
		if err != nil {
			return mcpErrorFrom(err)
		}
		return mcpJSON(map[string]any{"success": true, "fullName": fullName})

	case "update_job_config":
		job, rpcErr := requiredJob(arguments)
		if rpcErr != nil {
			return mcpError(rpcErr.Message)
		}
		rawScript, hasScript := arguments["script"]
		rawDescription, hasDescription := arguments["description"]
		scriptProvided := hasScript && rawScript != nil
		descriptionProvided := hasDescription && rawDescription != nil
		if !scriptProvided && !descriptionProvided {
			return mcpError("invalid_params: missing script or description")
		}
		script := argString(arguments, "script")
		if scriptProvided && strings.TrimSpace(script) == "" {
			return mcpError("invalid_params: script must not be empty")
		}
		if scriptProvided && len(script) > maxScriptBytes {
			return mcpError("invalid_params: script exceeds 2 MiB limit")
		}
		xmlText, err := client.GetJobConfig(ctx, job)
		if err != nil {
			return mcpJobError(job, err)
		}
		scriptChars := 0
		if scriptProvided {
			scriptChars = len([]rune(script))
		} else if current, parseErr := jenkins.ParseJobScript(xmlText); parseErr == nil {
			scriptChars = len([]rune(current))
		}
		fullName, err := client.UpdateJob(ctx, job, jenkins.JobUpdate{
			SetScript:      scriptProvided,
			Script:         script,
			SetDescription: descriptionProvided,
			Description:    argString(arguments, "description"),
		})
		if err != nil {
			return mcpJobError(job, err)
		}
		return mcpJSON(map[string]any{
			"updated":     true,
			"job":         fullName,
			"scriptChars": scriptChars,
		})

	case "delete_job":
		job, rpcErr := requiredJob(arguments)
		if rpcErr != nil {
			return mcpError(rpcErr.Message)
		}
		if err := client.DeleteJob(ctx, job); err != nil {
			return mcpJobError(job, err)
		}
		return mcpJSON(map[string]any{"deleted": true})

	case "add_job_to_view":
		view := strings.TrimSpace(argString(arguments, "view"))
		if view == "" {
			return mcpError("invalid_params: missing view name")
		}
		job, rpcErr := requiredJob(arguments)
		if rpcErr != nil {
			return mcpError(rpcErr.Message)
		}
		added, err := client.AddJobToView(ctx, view, job)
		if err != nil {
			return mcpErrorFrom(err)
		}
		return mcpJSON(map[string]any{"success": true, "added": added})

	case "trigger_build":
		job, rpcErr := requiredJob(arguments)
		if rpcErr != nil {
			return mcpError(rpcErr.Message)
		}
		params, _ := arguments["params"].(map[string]any)
		queueID, err := client.TriggerBuild(ctx, job, toForm(params))
		if err != nil {
			return mcpErrorFrom(err)
		}
		return mcpJSON(map[string]any{"success": true, "queueId": queueID})

	case "stop_build":
		job, rpcErr := requiredJob(arguments)
		if rpcErr != nil {
			return mcpError(rpcErr.Message)
		}
		number := argInt(arguments, "number", 0)
		if number <= 0 {
			return mcpError("invalid_params: missing build number")
		}
		if err := client.StopBuild(ctx, job, number); err != nil {
			return mcpErrorFrom(err)
		}
		return mcpJSON(map[string]any{"success": true})

	case "cancel_queue_item":
		id := argInt(arguments, "id", 0)
		if id <= 0 {
			return mcpError("invalid_params: missing queue item id")
		}
		if err := client.CancelQueueItem(ctx, id); err != nil {
			return mcpErrorFrom(err)
		}
		return mcpJSON(map[string]any{"success": true})

	default:
		return mcpError("unknown tool: " + tool)
	}
}

const (
	configPageDefaultChars = 8000
	configPageMaxChars     = 16000
	// maxScriptBytes 限制 create_job / update_job_config 的脚本大小，防止内存放大。
	maxScriptBytes = 2 << 20
)

// pagedText 是按字符（rune）切片后的分页结果。
type pagedText struct {
	Body      string
	Total     int
	Start     int
	End       int
	NextStart *int
	Truncated bool
}

// paginateText 按字符切片，尽量把收尾落在换行符上；换行点早于
// start+maxChars/2 时退回硬边界。各段首尾相接，拼接无损。
func paginateText(text string, start, maxChars int) pagedText {
	runes := []rune(text)
	total := len(runes)
	if start < 0 {
		start = 0
	}
	if start > total {
		start = total
	}
	if maxChars <= 0 {
		maxChars = configPageDefaultChars
	}
	if maxChars > configPageMaxChars {
		maxChars = configPageMaxChars
	}
	if start >= total {
		return pagedText{Body: "", Total: total, Start: start, End: start}
	}
	end := start + maxChars
	if end > total {
		end = total
	}
	if end < total {
		threshold := start + maxChars/2
		for index := end - 1; index >= threshold; index-- {
			if runes[index] == '\n' {
				end = index + 1
				break
			}
		}
	}
	page := pagedText{
		Body:      string(runes[start:end]),
		Total:     total,
		Start:     start,
		End:       end,
		Truncated: end < total,
	}
	if page.Truncated {
		next := end
		page.NextStart = &next
	}
	return page
}

// configPageMeta / scriptPageMeta 是分页返回首行的元信息（字段顺序固定）。
type configPageMeta struct {
	TotalChars int  `json:"totalChars"`
	Start      int  `json:"start"`
	End        int  `json:"end"`
	NextStart  *int `json:"nextStart"`
	Truncated  bool `json:"truncated"`
}

type scriptPageMeta struct {
	ScriptChars int  `json:"scriptChars"`
	Start       int  `json:"start"`
	End         int  `json:"end"`
	NextStart   *int `json:"nextStart"`
	Truncated   bool `json:"truncated"`
}

// pagedTextResult 组装分页返回：首行 [<TAG> META] JSON，随后是正文切片。
func pagedTextResult(tag string, meta any, body string) *MCPCallResult {
	encoded, err := json.Marshal(meta)
	if err != nil {
		return mcpError("internal: cannot encode page metadata")
	}
	return &MCPCallResult{Content: []MCPContent{{
		Type: "text",
		Text: "[" + tag + " META] " + string(encoded) + "\n" + body,
	}}}
}

func requiredJob(arguments map[string]any) (string, *Error) {
	job := argString(arguments, "job")
	if strings.TrimSpace(job) == "" {
		return "", invalidParams("missing job name")
	}
	return job, nil
}

// jobParamsFromArgs 解析 create_job 的 params 数组（freestyle 构建参数定义）。
func jobParamsFromArgs(arguments map[string]any) ([]jenkins.JobParam, *Error) {
	raw, ok := arguments["params"]
	if !ok || raw == nil {
		return nil, nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, invalidParams("params must be an array")
	}
	result := make([]jenkins.JobParam, 0, len(items))
	for index, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, invalidParams(fmt.Sprintf("params[%d] must be an object", index))
		}
		param := jenkins.JobParam{
			Name:        strings.TrimSpace(argString(entry, "name")),
			Type:        strings.TrimSpace(argString(entry, "type")),
			Description: argString(entry, "description"),
			Default:     argString(entry, "default"),
		}
		if param.Name == "" {
			return nil, invalidParams(fmt.Sprintf("params[%d].name is required", index))
		}
		if choices, ok := entry["choices"].([]any); ok {
			param.Choices = make([]string, 0, len(choices))
			for _, choice := range choices {
				param.Choices = append(param.Choices, fmt.Sprint(choice))
			}
		}
		result = append(result, param)
	}
	return result, nil
}

func argString(arguments map[string]any, key string) string {
	value, ok := arguments[key]
	if !ok || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

func argInt(arguments map[string]any, key string, fallback int) int {
	value, ok := arguments[key]
	if !ok || value == nil {
		return fallback
	}
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	case string:
		var parsed int
		if _, err := fmt.Sscanf(strings.TrimSpace(typed), "%d", &parsed); err == nil {
			return parsed
		}
	}
	return fallback
}

func mcpJSON(value any) *MCPCallResult {
	encoded, err := json.Marshal(value)
	if err != nil {
		return mcpError("internal: cannot encode tool result")
	}
	return &MCPCallResult{
		Content: []MCPContent{{Type: "text", Text: string(encoded)}},
	}
}

func mcpError(message string) *MCPCallResult {
	return &MCPCallResult{
		Content: []MCPContent{{Type: "text", Text: message}},
		IsError: true,
	}
}

func mcpErrorFrom(err error) *MCPCallResult {
	var apiErr *jenkins.APIError
	if errors.As(err, &apiErr) {
		return mcpError(string(apiErr.Kind) + ": " + apiErr.Message)
	}
	return mcpError("internal: " + err.Error())
}

// mcpJobError 把「任务不存在」统一成带任务名的明确错误，其余错误走常规映射。
func mcpJobError(job string, err error) *MCPCallResult {
	var apiErr *jenkins.APIError
	if errors.As(err, &apiErr) && apiErr.Kind == jenkins.ErrNotFound {
		return mcpError(fmt.Sprintf("not_found: job %q not found", job))
	}
	return mcpErrorFrom(err)
}

func mcpTools(readOnly bool) []MCPTool {
	read := map[string]any{"readOnlyHint": true}

	tools := []MCPTool{
		{
			Name:        "list_jobs",
			Description: "List Jenkins jobs in a view or folder. Folders have isFolder=true. Folder takes precedence over view.",
			InputSchema: connectionToolSchema(map[string]any{
				"folder": stringSchema("Folder full name, e.g. team/api. Omit for the root."),
				"view":   stringSchema("Jenkins view name, e.g. Builds. Ignored when folder is set."),
				"filter": stringSchema("Case-insensitive substring filter on job name."),
				"limit":  numberSchema("Maximum number of jobs (default 50, max 200)."),
			}),
			Annotations: read,
		},
		{
			Name:        "get_job",
			Description: "Get one Jenkins job, including its parameter definitions and last build.",
			InputSchema: connectionToolSchema(map[string]any{
				"job": stringSchema("Job full name, e.g. team/demo."),
			}, "job"),
			Annotations: read,
		},
		{
			Name:        "get_job_config",
			Description: "Read the raw config.xml of a Jenkins job, paginated by characters (default 8000, max 16000). The first line is a [CONFIG META] JSON header (totalChars, start, end, nextStart, truncated); pass nextStart as start to continue.",
			InputSchema: connectionToolSchema(map[string]any{
				"job":      stringSchema("Job full name, e.g. team/demo."),
				"start":    numberSchema("Character offset to start from (default 0)."),
				"maxChars": numberSchema("Maximum characters to return (default 8000, max 16000)."),
			}, "job"),
			Annotations: read,
		},
		{
			Name:        "get_job_script",
			Description: "Read the Groovy pipeline script of a Jenkins job (the <script> inside <definition>), XML-unescaped once and paginated by characters (default 8000, max 16000). The first line is a [SCRIPT META] JSON header (scriptChars, start, end, nextStart, truncated).",
			InputSchema: connectionToolSchema(map[string]any{
				"job":      stringSchema("Job full name, e.g. team/demo."),
				"start":    numberSchema("Character offset to start from (default 0)."),
				"maxChars": numberSchema("Maximum characters to return (default 8000, max 16000)."),
			}, "job"),
			Annotations: read,
		},
		{
			Name:        "list_builds",
			Description: "List recent builds of a Jenkins job, newest first.",
			InputSchema: connectionToolSchema(map[string]any{
				"job":   stringSchema("Job full name, e.g. team/demo."),
				"limit": numberSchema("Maximum number of builds (default 20, max 100)."),
			}, "job"),
			Annotations: read,
		},
		{
			Name:        "get_build",
			Description: "Get one build: result, duration, causes, parameters, change set and artifacts.",
			InputSchema: connectionToolSchema(map[string]any{
				"job":    stringSchema("Job full name, e.g. team/demo."),
				"number": numberSchema("Build number."),
			}, "job", "number"),
			Annotations: read,
		},
		{
			Name:        "get_console_log",
			Description: "Read one chunk of a build console log. Use nextStart from the metadata block to continue.",
			InputSchema: connectionToolSchema(map[string]any{
				"job":    stringSchema("Job full name, e.g. team/demo."),
				"number": numberSchema("Build number."),
				"start":  numberSchema("Byte offset to start from (default 0)."),
			}, "job", "number"),
			Annotations: read,
		},
		{
			Name:        "list_queue",
			Description: "List queued builds with their blocking reasons.",
			InputSchema: connectionToolSchema(map[string]any{}),
			Annotations: read,
		},
		{
			Name:        "list_nodes",
			Description: "List Jenkins nodes with online status, executors and labels.",
			InputSchema: connectionToolSchema(map[string]any{}),
			Annotations: read,
		},
	}

	if readOnly {
		return tools
	}

	return append(tools,
		MCPTool{
			Name:        "create_job",
			Description: "Create a Jenkins job (freestyle or pipeline) in the root or inside a folder. Freestyle accepts build parameter definitions; pipeline parameters must live in the script.",
			InputSchema: connectionToolSchema(map[string]any{
				"name": stringSchema("Job name, e.g. demo."),
				"kind": map[string]any{
					"type":        "string",
					"description": "Job kind (default freestyle).",
					"enum":        []string{"freestyle", "pipeline"},
				},
				"folder":      stringSchema("Folder full name to create the job in, e.g. team. Omit for the root."),
				"description": stringSchema("Optional job description."),
				"script":      stringSchema("Pipeline script (Groovy). Required when kind is pipeline."),
				"params": map[string]any{
					"type":        "array",
					"description": "Build parameter definitions for freestyle jobs. Pipeline jobs must define parameters in the script instead.",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"name":        stringSchema("Parameter name, e.g. BRANCH."),
							"type":        map[string]any{"type": "string", "description": "string (default), bool or choice.", "enum": []string{"string", "bool", "choice"}},
							"description": stringSchema("Optional parameter description."),
							"default":     stringSchema("Default value; bool takes \"true\"/\"false\"."),
							"choices":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Options for choice type; the first one is the default."},
						},
						"required": []string{"name"},
					},
				},
			}, "name"),
			Annotations: map[string]any{
				"readOnlyHint":    false,
				"destructiveHint": false,
				"idempotentHint":  false,
			},
		},
		MCPTool{
			Name:        "update_job_config",
			Description: "Update an existing Jenkins job's config.xml in place: script replaces only the pipeline <definition>/<script> text, description replaces only the top-level <description>; all other nodes are preserved. Requires user confirmation in the host.",
			InputSchema: connectionToolSchema(map[string]any{
				"job":         stringSchema("Job full name, e.g. team/demo."),
				"script":      stringSchema("New pipeline script (Groovy). Only the <script> inside <definition> is replaced."),
				"description": stringSchema("New job description. Pass an empty string to clear it."),
			}, "job"),
			Annotations: map[string]any{
				"readOnlyHint":    false,
				"destructiveHint": false,
				"idempotentHint":  true,
			},
		},
		MCPTool{
			Name:        "delete_job",
			Description: "Delete a Jenkins job. Requires user confirmation in the host.",
			InputSchema: connectionToolSchema(map[string]any{
				"job": stringSchema("Job full name, e.g. team/demo."),
			}, "job"),
			Annotations: map[string]any{
				"readOnlyHint":    false,
				"destructiveHint": true,
				"idempotentHint":  true,
			},
		},
		MCPTool{
			Name:        "add_job_to_view",
			Description: "Add a Jenkins job to a ListView so it shows up in that view. No-op when the job is already in the view.",
			InputSchema: connectionToolSchema(map[string]any{
				"view": stringSchema("View name, e.g. Builds."),
				"job":  stringSchema("Job full name, e.g. team/demo."),
			}, "view", "job"),
			Annotations: map[string]any{
				"readOnlyHint":    false,
				"destructiveHint": false,
				"idempotentHint":  true,
			},
		},
		MCPTool{
			Name:        "trigger_build",
			Description: "Trigger a Jenkins build, optionally with parameters. Requires user confirmation in the host.",
			InputSchema: connectionToolSchema(map[string]any{
				"job":    stringSchema("Job full name, e.g. team/demo."),
				"params": objectSchema(map[string]any{}),
			}, "job"),
			Annotations: map[string]any{
				"readOnlyHint":    false,
				"destructiveHint": false,
				"idempotentHint":  false,
			},
		},
		MCPTool{
			Name:        "stop_build",
			Description: "Stop a running Jenkins build. Requires user confirmation in the host.",
			InputSchema: connectionToolSchema(map[string]any{
				"job":    stringSchema("Job full name, e.g. team/demo."),
				"number": numberSchema("Build number."),
			}, "job", "number"),
			Annotations: map[string]any{
				"readOnlyHint":    false,
				"destructiveHint": true,
				"idempotentHint":  true,
			},
		},
		MCPTool{
			Name:        "cancel_queue_item",
			Description: "Cancel a queued Jenkins build. Requires user confirmation in the host.",
			InputSchema: connectionToolSchema(map[string]any{
				"id": numberSchema("Queue item id."),
			}, "id"),
			Annotations: map[string]any{
				"readOnlyHint":    false,
				"destructiveHint": true,
				"idempotentHint":  true,
			},
		},
	)
}

func connectionToolSchema(properties map[string]any, required ...string) map[string]any {
	properties["connectionId"] = stringSchema("DBX connection ID supplied by the host.")
	return objectSchema(properties, required...)
}

func objectSchema(properties map[string]any, required ...string) map[string]any {
	schema := map[string]any{
		"type":       "object",
		"properties": properties,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func stringSchema(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func numberSchema(description string) map[string]any {
	return map[string]any{"type": "number", "description": description}
}
