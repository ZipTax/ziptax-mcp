package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// testAPIKey is a made-up key, distinctive enough that finding it in a
// tool result can only mean the result echoed it.
const testAPIKey = "zt-test-key-7f3a9c2e1b"

// apiKeyTools are the tools that call the ZipTax API with the caller's
// key, each with arguments that pass its own validation.
var apiKeyTools = []struct {
	name    string
	handler func(*ZipTaxClient) server.ToolHandlerFunc
	args    map[string]any
}{
	{"lookup_tax_rate", lookupTaxRateHandler, map[string]any{"address": "200 Spectrum Center Dr, Irvine, CA 92618"}},
	{"get_account_metrics", getAccountMetricsHandler, nil},
}

// callTool runs handler with apiKey in the X-API-KEY header and returns
// the result's text.
func callTool(t *testing.T, handler server.ToolHandlerFunc, apiKey string, args map[string]any) (string, bool) {
	t.Helper()
	request := mcp.CallToolRequest{Header: http.Header{"X-Api-Key": {apiKey}}}
	request.Params.Arguments = args
	result, err := handler(t.Context(), request)
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if len(result.Content) != 1 {
		t.Fatalf("got %d content items, want 1", len(result.Content))
	}
	text, ok := result.Content[0].(mcp.TextContent)
	if !ok {
		t.Fatalf("content is %T, want mcp.TextContent", result.Content[0])
	}
	return text.Text, result.IsError
}

func TestToolsSendTheAPIKeyInTheHeaderOnly(t *testing.T) {
	for _, tool := range apiKeyTools {
		t.Run(tool.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("X-API-KEY"); got != testAPIKey {
					t.Errorf("X-API-KEY = %q, want the caller's key", got)
				}
				if _, ok := r.URL.Query()["key"]; ok {
					t.Error("request URL carries a key query parameter")
				}
				if strings.Contains(r.URL.String(), testAPIKey) {
					t.Error("request URL carries the API key")
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"ok":true}`))
			}))
			defer ts.Close()

			text, isError := callTool(t, tool.handler(NewZipTaxClient(ts.URL)), testAPIKey, tool.args)
			if isError {
				t.Fatalf("unexpected tool error: %s", text)
			}
		})
	}
}

func TestToolErrorsDoNotCarryTheAPIKey(t *testing.T) {
	// A server that has been closed refuses connections.
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()

	// A server that never answers, against a client that gives up first.
	release := make(chan struct{})
	stalled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer stalled.Close()
	defer close(release)

	upstreams := []struct {
		name    string
		baseURL string
		timeout time.Duration
	}{
		{"connection refused", closedURL, 0},
		{"timeout", stalled.URL, 50 * time.Millisecond},
	}

	for _, tool := range apiKeyTools {
		for _, up := range upstreams {
			t.Run(tool.name+"/"+up.name, func(t *testing.T) {
				client := NewZipTaxClient(up.baseURL)
				if up.timeout > 0 {
					client.httpClient.Timeout = up.timeout
				}

				text, isError := callTool(t, tool.handler(client), testAPIKey, tool.args)
				if !isError {
					t.Fatalf("expected a tool error, got %q", text)
				}
				// Guard against passing for the wrong reason: the error
				// must come from the transport, whose text quotes the URL.
				if !strings.Contains(text, "API request failed") {
					t.Fatalf("expected a transport error, got %q", text)
				}
				if strings.Contains(text, testAPIKey) {
					t.Errorf("tool error carries the API key: %q", text)
				}
				if strings.Contains(text, "key=") {
					t.Errorf("tool error carries a key query parameter: %q", text)
				}
			})
		}
	}
}

// A key with a control character can reach the client through the legacy
// ?key= fallback, which URL-decodes it into the X-API-KEY header. net/http
// refuses to send such a header value, and its error must not quote it.
func TestToolErrorsDoNotCarryAnUnsendableAPIKey(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("API was called with an invalid header value")
	}))
	defer ts.Close()

	const first, second = "zt-test-key-7f3a", "9c2e1b-after-newline"
	for _, tool := range apiKeyTools {
		t.Run(tool.name, func(t *testing.T) {
			text, isError := callTool(t, tool.handler(NewZipTaxClient(ts.URL)), first+"\n"+second, tool.args)
			if !isError {
				t.Fatalf("expected a tool error, got %q", text)
			}
			if strings.Contains(text, first) || strings.Contains(text, second) {
				t.Errorf("tool error carries part of the API key: %q", text)
			}
		})
	}
}
