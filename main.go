package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	defaultGoogleDistanceMatrixBaseURL = "https://maps.googleapis.com/maps/api/distancematrix/json"
	defaultHTTPAddress                 = ":8080"
	defaultHTTPPath                    = "/mcp"
	defaultTransport                   = "stdio"
	defaultMode                        = "driving"
	defaultRequestTimeout              = 10 * time.Second
	defaultShutdownTimeout             = 5 * time.Second
	serverName                         = "distance-matrix-mcp"
	serverVersion                      = "0.1.0"
)

type runtimeConfig struct {
	GoogleMapsAPIKey            string
	GoogleDistanceMatrixBaseURL string
	Transport                   string
	HTTPAddress                 string
	HTTPPath                    string
	HTTPStateless               bool
	HTTPJSONResponse            bool
	RequestTimeout              time.Duration
}

func main() {
	if err := run(); err != nil {
		slog.Error("server failed", "error", err)
		os.Exit(1)
	}
}

// run loads configuration, wires the MCP server, and starts the selected transport.
//
// Args:
//
//	none
//
// Returns:
//
//	An error when configuration, startup, or runtime execution fails.
func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, err := loadRuntimeConfig(os.Getenv, os.Args[1:])
	if err != nil {
		return err
	}

	service := newDistanceMatrixService(cfg)
	server := newMCPServer(service)

	switch cfg.Transport {
	case "stdio":
		return server.Run(ctx, &mcp.StdioTransport{})
	case "http":
		return runHTTPServer(ctx, server, cfg)
	default:
		return fmt.Errorf("unsupported MCP transport %q", cfg.Transport)
	}
}

// loadRuntimeConfig resolves flags and environment variables into runtime configuration.
//
// Args:
//
//	getenv: Environment lookup function used for testability.
//	args: Command-line arguments used to override environment defaults.
//
// Returns:
//
//	The parsed runtime configuration or an error when required settings are missing.
func loadRuntimeConfig(getenv func(string) string, args []string) (runtimeConfig, error) {
	cfg := runtimeConfig{}
	flags := flag.NewFlagSet(serverName, flag.ContinueOnError)

	transportDefault := valueOrDefault(getenv("MCP_TRANSPORT"), defaultTransport)
	httpAddressDefault := valueOrDefault(getenv("MCP_HTTP_ADDR"), defaultHTTPAddress)
	httpPathDefault := valueOrDefault(getenv("MCP_HTTP_PATH"), defaultHTTPPath)
	httpStatelessDefault := boolEnv(getenv("MCP_HTTP_STATELESS"), true)
	httpJSONResponseDefault := boolEnv(getenv("MCP_HTTP_JSON_RESPONSE"), false)
	baseURLDefault := valueOrDefault(getenv("GOOGLE_DISTANCE_MATRIX_BASE_URL"), defaultGoogleDistanceMatrixBaseURL)
	timeoutDefault := durationEnv(getenv("GOOGLE_DISTANCE_MATRIX_TIMEOUT"), defaultRequestTimeout)

	flags.SetOutput(io.Discard)
	flags.StringVar(&cfg.GoogleMapsAPIKey, "google-maps-api-key", getenv("GOOGLE_MAPS_API_KEY"), "Google Maps API key used for Distance Matrix requests")
	flags.StringVar(&cfg.GoogleDistanceMatrixBaseURL, "google-distance-matrix-base-url", baseURLDefault, "Google Distance Matrix base URL")
	flags.StringVar(&cfg.Transport, "transport", transportDefault, "MCP transport to serve: stdio or http")
	flags.StringVar(&cfg.HTTPAddress, "http-addr", httpAddressDefault, "Address for streamable HTTP mode")
	flags.StringVar(&cfg.HTTPPath, "http-path", httpPathDefault, "Path for streamable HTTP MCP requests")
	flags.BoolVar(&cfg.HTTPStateless, "http-stateless", httpStatelessDefault, "Serve HTTP MCP in stateless mode")
	flags.BoolVar(&cfg.HTTPJSONResponse, "http-json-response", httpJSONResponseDefault, "Serve JSON responses instead of SSE for HTTP MCP")
	flags.DurationVar(&cfg.RequestTimeout, "request-timeout", timeoutDefault, "Timeout for upstream Google Distance Matrix requests")
	if err := flags.Parse(args); err != nil {
		return runtimeConfig{}, err
	}

	if cfg.GoogleMapsAPIKey == "" {
		return runtimeConfig{}, errors.New("missing GOOGLE_MAPS_API_KEY")
	}
	if cfg.Transport != "stdio" && cfg.Transport != "http" {
		return runtimeConfig{}, fmt.Errorf("MCP transport must be \"stdio\" or \"http\", got %q", cfg.Transport)
	}
	if cfg.HTTPPath == "" || cfg.HTTPPath[0] != '/' {
		return runtimeConfig{}, errors.New("http path must start with '/'")
	}
	if cfg.RequestTimeout <= 0 {
		return runtimeConfig{}, errors.New("request timeout must be greater than zero")
	}

	return cfg, nil
}

// newMCPServer creates the MCP server and registers the Distance Matrix tool.
//
// Args:
//
//	service: Google Distance Matrix integration used by the tool handler.
//
// Returns:
//
//	A configured MCP server ready to run over stdio or HTTP.
func newMCPServer(service *distanceMatrixService) *mcp.Server {
	server := mcp.NewServer(
		&mcp.Implementation{
			Name:    serverName,
			Version: serverVersion,
			Title:   "Google Distance Matrix MCP",
		},
		&mcp.ServerOptions{
			Instructions: "Use the distance_matrix tool to fetch travel distance and duration data from the Google Maps Distance Matrix API.",
		},
	)

	openWorld := true
	mcp.AddTool(server, &mcp.Tool{
		Name:        "distance_matrix",
		Title:       "Google Distance Matrix",
		Description: "Fetch travel distance, duration, and per-route statuses from the Google Maps Distance Matrix API.",
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:   true,
			IdempotentHint: true,
			OpenWorldHint:  &openWorld,
		},
	}, service.handleDistanceMatrix)

	return server
}

// runHTTPServer starts the streamable HTTP MCP server and a basic health endpoint.
//
// Args:
//
//	ctx: Shutdown context tied to process signals.
//	server: MCP server instance shared by incoming requests.
//	cfg: Runtime configuration for the HTTP transport.
//
// Returns:
//
//	An error if the HTTP server fails to start or shut down cleanly.
func runHTTPServer(ctx context.Context, server *mcp.Server, cfg runtimeConfig) error {
	mux := http.NewServeMux()
	mux.Handle(cfg.HTTPPath, mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server {
			return server
		},
		&mcp.StreamableHTTPOptions{
			Stateless:    cfg.HTTPStateless,
			JSONResponse: cfg.HTTPJSONResponse,
		},
	))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","service":"distance-matrix-mcp"}`))
	})

	httpServer := &http.Server{
		Addr:              cfg.HTTPAddress,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), defaultShutdownTimeout)
		defer cancel()
		return httpServer.Shutdown(shutdownCtx)
	}
}

// valueOrDefault returns a fallback string when the input is empty.
//
// Args:
//
//	value: Candidate string value.
//	fallback: Value used when the candidate is empty.
//
// Returns:
//
//	The candidate value when set, otherwise the fallback.
func valueOrDefault(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// boolEnv parses a boolean environment variable with a fallback.
//
// Args:
//
//	value: Raw environment variable value.
//	fallback: Value used when parsing fails or the variable is unset.
//
// Returns:
//
//	The parsed boolean or the fallback.
func boolEnv(value string, fallback bool) bool {
	parsed, err := strconv.ParseBool(value)
	if value == "" || err != nil {
		return fallback
	}
	return parsed
}

// durationEnv parses a duration environment variable with a fallback.
//
// Args:
//
//	value: Raw environment variable value.
//	fallback: Value used when parsing fails or the variable is unset.
//
// Returns:
//
//	The parsed duration or the fallback.
func durationEnv(value string, fallback time.Duration) time.Duration {
	parsed, err := time.ParseDuration(value)
	if value == "" || err != nil {
		return fallback
	}
	return parsed
}
