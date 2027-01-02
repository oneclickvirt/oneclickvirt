package mcp

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestMCPStdioDoesNotRespondToNotifications(t *testing.T) {
	s := NewMCPServer("http://127.0.0.1:8888", "")
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","method":"notifications/unknown"}
{"jsonrpc":"2.0","id":0,"method":"tools/list"}
{"jsonrpc":"2.0","id":null,"method":"initialized"}
`)
	var output bytes.Buffer
	if err := s.runStdio(input, &output); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(&output)
	for _, id := range []string{"1", "0", "null"} {
		var result struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
		}
		if err := decoder.Decode(&result); err != nil {
			t.Fatal(err)
		}
		if string(result.ID) != id || len(result.Result) == 0 {
			t.Fatalf("unexpected MCP response for ID %s: %+v", id, result)
		}
	}
	if err := decoder.Decode(new(JSONRPCResponse)); err != io.EOF {
		t.Fatalf("unexpected extra response: %v", err)
	}
}

func TestMCPInstanceLogsAreScopedOperationRecords(t *testing.T) {
	s := NewMCPServer("http://oneclickvirt.test", "test-token")
	s.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if q := r.URL.Query(); r.URL.Path != "/api/v1/admin/tasks" || q.Get("instanceId") != "42" || q.Get("pageSize") != "100" {
			t.Fatalf("unexpected task URL %s", r.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{
			"code":200,"data":{"list":[
				{"id":1,"instanceId":42,"taskType":"create","status":"completed","progress":100,"taskData":"fixture-secret","errorMessage":"fixture-error"},
				{"id":2,"instanceId":99,"taskType":"other-instance-task"}
			]}
		}`))}, nil
	})}
	result, err := s.getInstanceLogs(map[string]interface{}{"instance_id": 42, "lines": 1000})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"source":"controller_tasks"`, `"taskType":"create"`, `"status":"completed"`} {
		if !strings.Contains(result, want) {
			t.Fatalf("missing %s in %s", want, result)
		}
	}
	for _, omitted := range []string{"other-instance-task", "fixture-secret", "fixture-error"} {
		if strings.Contains(result, omitted) {
			t.Fatalf("included unscoped or sensitive task data: %s", result)
		}
	}
}

func TestMCPRegistersMetricsResourceAndPrompt(t *testing.T) {
	s := NewMCPServer("http://127.0.0.1:8888", "token")

	toolsResp := s.HandleRequest(JSONRPCRequest{JSONRPC: "2.0", ID: 1, Method: "tools/list"})
	if toolsResp.Error != nil {
		t.Fatalf("tools/list returned error: %v", toolsResp.Error)
	}
	toolsJSON := mustJSON(t, toolsResp.Result)
	if !strings.Contains(toolsJSON, "get_metrics") {
		t.Fatalf("tools/list missing get_metrics: %s", toolsJSON)
	}

	resourcesResp := s.HandleRequest(JSONRPCRequest{JSONRPC: "2.0", ID: 2, Method: "resources/list"})
	resourcesJSON := mustJSON(t, resourcesResp.Result)
	if !strings.Contains(resourcesJSON, "oneclickvirt://config/system") {
		t.Fatalf("resources/list missing config/system: %s", resourcesJSON)
	}

	promptsResp := s.HandleRequest(JSONRPCRequest{JSONRPC: "2.0", ID: 3, Method: "prompts/list"})
	promptsJSON := mustJSON(t, promptsResp.Result)
	if !strings.Contains(promptsJSON, "quick_status_check") {
		t.Fatalf("prompts/list missing quick_status_check: %s", promptsJSON)
	}
}

func TestMCPPromptGetRendersTemplate(t *testing.T) {
	s := NewMCPServer("http://127.0.0.1:8888", "token")
	params := mustRawJSON(t, map[string]interface{}{
		"name": "troubleshoot_instance",
		"arguments": map[string]interface{}{
			"instance_id": 42,
		},
	})

	resp := s.HandleRequest(JSONRPCRequest{JSONRPC: "2.0", ID: 1, Method: "prompts/get", Params: params})
	if resp.Error != nil {
		t.Fatalf("prompts/get returned error: %v", resp.Error)
	}
	resultJSON := mustJSON(t, resp.Result)
	if !strings.Contains(resultJSON, "instance 42") || !strings.Contains(resultJSON, "get_metrics") {
		t.Fatalf("prompt template did not include expected guidance: %s", resultJSON)
	}
}

func TestMCPMetricsAndResourceReadUseExpectedAPIPaths(t *testing.T) {
	var paths []string
	s := NewMCPServer("http://oneclickvirt.test", "test-token")
	s.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.String())
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Fatalf("Authorization header = %q", got)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
			Request:    r,
		}, nil
	})}

	metricsParams := mustRawJSON(t, map[string]interface{}{
		"name": "get_metrics",
		"arguments": map[string]interface{}{
			"provider_id": 7,
		},
	})
	metricsResp := s.HandleRequest(JSONRPCRequest{JSONRPC: "2.0", ID: 1, Method: "tools/call", Params: metricsParams})
	if metricsResp.Error != nil {
		t.Fatalf("tools/call get_metrics returned error: %v", metricsResp.Error)
	}

	resourceParams := mustRawJSON(t, map[string]interface{}{
		"uri": "oneclickvirt://health/status",
	})
	resourceResp := s.HandleRequest(JSONRPCRequest{JSONRPC: "2.0", ID: 2, Method: "resources/read", Params: resourceParams})
	if resourceResp.Error != nil {
		t.Fatalf("resources/read returned error: %v", resourceResp.Error)
	}

	joined := strings.Join(paths, "\n")
	if !strings.Contains(joined, "/api/v1/admin/providers/7/monitoring/resources") {
		t.Fatalf("missing provider metrics path, got:\n%s", joined)
	}
	if !strings.Contains(joined, "/api/v1/health") {
		t.Fatalf("missing health resource path, got:\n%s", joined)
	}
}

func mustJSON(t *testing.T, value interface{}) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	return string(data)
}

func mustRawJSON(t *testing.T, value interface{}) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	return data
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestListImagesReportsBootCaveatWithoutSignedURLs(t *testing.T) {
	s := NewMCPServer("http://oneclickvirt.test", "test-token")
	s.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/api/v1/admin/system-images" || q.Get("providerType") != "proxmox" || q.Get("instanceType") != "container" || q.Get("osType") != "centos" || q.Get("architecture") != "amd64" || q.Get("search") != "test&more" || q.Get("pageSize") != "20" {
			t.Fatalf("unexpected request %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":200,"data":{"list":[{"id":13,"name":"legacy","status":"inactive","guestBootTimeoutSeconds":901,"bootWarning":"requires_cgroup_v1","url":"signed-secret","description":"admin-only"},{"id":14,"name":"debian"}]}}`))}, nil
	})}
	result, err := s.executeTool("list_images", map[string]interface{}{"search": "test&more", "os_type": "centos", "architecture": "amd64", "provider_type": "proxmox", "instance_type": "container"})
	if err != nil || !strings.Contains(result, `"guestBootTimeoutSeconds":901`) || strings.Count(result, "requires_cgroup_v1") != 1 || !strings.Contains(result, "inactive") || strings.Contains(result, "signed-secret") || strings.Contains(result, "admin-only") {
		t.Fatalf("result %s, err %v", result, err)
	}
	if _, err := s.listImages(map[string]interface{}{"pageSize": 101}); err == nil {
		t.Fatal("accepted an unbounded catalog query")
	}
}

func TestCatalogUsesNodeImagesAndOmitsDownloadCredentials(t *testing.T) {
	s := NewMCPServer("http://oneclickvirt.test", "test-token")
	s.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Path != "/api/v1/user/images/filtered" || r.URL.Query().Get("provider_id") != "3" || r.URL.Query().Get("instance_type") != "container" {
			t.Fatalf("unexpected request %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":200,"data":[{"name":"idroid","osType":"ios","architecture":"arm64","minDiskMB":40960,"imageUrl":"signed-secret","description":"private","descriptionEn":"private-en","descriptionZh":"private-zh","setupMode":"auto_init"}]}`))}, nil
	})}
	output, err := s.executeTool("catalog", map[string]interface{}{"provider_id": 3, "instance_type": "container"})
	if err != nil || !strings.Contains(output, `"osType":"ios"`) || !strings.Contains(output, `"minDiskMB":40960`) || !strings.Contains(output, `"setupMode":"auto_init"`) || strings.Contains(output, "signed-secret") || strings.Contains(output, "private") {
		t.Fatalf("bad catalog: %s %v", output, err)
	}
	if _, err = s.executeTool("catalog", map[string]interface{}{"provider_id": 3, "instance_type": "any"}); err == nil {
		t.Fatal("invalid instance type accepted")
	}
}
