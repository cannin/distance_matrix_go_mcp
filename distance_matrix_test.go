package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestLoadRuntimeConfigRequiresAPIKey(t *testing.T) {
	t.Helper()

	_, err := loadRuntimeConfig(func(string) string { return "" }, nil)
	if err == nil || !strings.Contains(err.Error(), "GOOGLE_MAPS_API_KEY") {
		t.Fatalf("expected missing API key error, got %v", err)
	}
}

func TestLoadRuntimeConfigDefaultsToStdio(t *testing.T) {
	t.Helper()

	cfg, err := loadRuntimeConfig(func(key string) string {
		if key == "GOOGLE_MAPS_API_KEY" {
			return "test-key"
		}
		return ""
	}, nil)
	if err != nil {
		t.Fatalf("loadRuntimeConfig returned error: %v", err)
	}
	if cfg.Transport != "stdio" {
		t.Fatalf("expected default transport stdio, got %s", cfg.Transport)
	}
}

func TestFetchDistanceMatrixBuildsQueryAndNormalizesResponse(t *testing.T) {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("origins"); got != "Baltimore,MD" {
			t.Fatalf("unexpected origins query: %s", got)
		}
		if got := r.URL.Query().Get("destinations"); got != "Washington,DC" {
			t.Fatalf("unexpected destinations query: %s", got)
		}
		if got := r.URL.Query().Get("mode"); got != "driving" {
			t.Fatalf("unexpected mode query: %s", got)
		}
		if got := r.URL.Query().Get("key"); got != "test-key" {
			t.Fatalf("unexpected API key query: %s", got)
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{
			"destination_addresses": ["Washington, DC, USA"],
			"origin_addresses": ["Baltimore, MD, USA"],
			"rows": [{
				"elements": [{
					"status": "OK",
					"distance": {"text": "39.7 mi", "value": 63874},
					"duration": {"text": "58 mins", "value": 3480},
					"duration_in_traffic": {"text": "1 hour 7 mins", "value": 4020}
				}]
			}],
			"status": "OK"
		}`)
	}))
	defer server.Close()

	service := newDistanceMatrixService(runtimeConfig{
		GoogleMapsAPIKey:            "test-key",
		GoogleDistanceMatrixBaseURL: server.URL,
		RequestTimeout:              3 * time.Second,
	})

	output, err := service.fetchDistanceMatrix(context.Background(), distanceMatrixInput{
		Origins:      "Baltimore,MD",
		Destinations: "Washington,DC",
	})
	if err != nil {
		t.Fatalf("fetchDistanceMatrix returned error: %v", err)
	}

	if output.Status != "OK" {
		t.Fatalf("unexpected status: %s", output.Status)
	}
	if output.Request.Mode != "driving" {
		t.Fatalf("expected default mode driving, got %s", output.Request.Mode)
	}
	if len(output.Routes) != 1 {
		t.Fatalf("expected one normalized route, got %d", len(output.Routes))
	}
	if got := output.Routes[0].DurationInTraffic.Text; got != "1 hour 7 mins" {
		t.Fatalf("unexpected duration_in_traffic text: %s", got)
	}
}

func TestDistanceMatrixToolOverMCP(t *testing.T) {
	t.Helper()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{
			"destination_addresses": ["Washington, DC, USA"],
			"origin_addresses": ["Baltimore, MD, USA"],
			"rows": [{
				"elements": [{
					"status": "OK",
					"distance": {"text": "39.7 mi", "value": 63874},
					"duration": {"text": "58 mins", "value": 3480}
				}]
			}],
			"status": "OK"
		}`)
	}))
	defer upstream.Close()

	service := newDistanceMatrixService(runtimeConfig{
		GoogleMapsAPIKey:            "test-key",
		GoogleDistanceMatrixBaseURL: upstream.URL,
		RequestTimeout:              3 * time.Second,
	})

	server := newMCPServer(service)
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0.0.1"}, nil)

	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server connect failed: %v", err)
	}

	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect failed: %v", err)
	}
	defer session.Close()

	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "distance_matrix",
		Arguments: map[string]any{
			"origins":      "Baltimore,MD",
			"destinations": "Washington,DC",
		},
	})
	if err != nil {
		t.Fatalf("tool call failed: %v", err)
	}
	if result.IsError {
		t.Fatalf("tool call returned tool error")
	}

	if len(result.Content) == 0 {
		t.Fatalf("expected text content from tool call")
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected text content, got %T", result.Content[0])
	}
	if !strings.Contains(text.Text, "Baltimore, MD, USA -> Washington, DC, USA") {
		t.Fatalf("unexpected text summary: %s", text.Text)
	}

	structuredJSON, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatalf("failed to marshal structured content: %v", err)
	}
	if !strings.Contains(string(structuredJSON), `"status":"OK"`) {
		t.Fatalf("structured content did not include normalized status: %s", structuredJSON)
	}
}
