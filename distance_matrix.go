package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var (
	errEmptyOrigins      = errors.New("origins is required")
	errEmptyDestinations = errors.New("destinations is required")
	errBothTimesSet      = errors.New("arrival_time and departure_time cannot both be set")
)

var validModes = map[string]bool{
	"driving":   true,
	"walking":   true,
	"bicycling": true,
	"transit":   true,
}

// distanceMatrixInput defines the tool input schema exposed to MCP clients.
type distanceMatrixInput struct {
	Origins                  string `json:"origins" jsonschema:"Origin location or pipe-delimited list of origin locations"`
	Destinations             string `json:"destinations" jsonschema:"Destination location or pipe-delimited list of destination locations"`
	Mode                     string `json:"mode,omitempty" jsonschema:"Travel mode: driving, walking, bicycling, or transit"`
	Language                 string `json:"language,omitempty" jsonschema:"Optional language code used by Google for localized strings"`
	Region                   string `json:"region,omitempty" jsonschema:"Optional region code that biases geocoding"`
	Units                    string `json:"units,omitempty" jsonschema:"Optional unit system, usually metric or imperial"`
	DepartureTime            string `json:"departure_time,omitempty" jsonschema:"Optional departure time as unix timestamp or the literal now"`
	ArrivalTime              string `json:"arrival_time,omitempty" jsonschema:"Optional arrival time as unix timestamp"`
	TrafficModel             string `json:"traffic_model,omitempty" jsonschema:"Optional traffic model for driving requests with departure_time"`
	TransitMode              string `json:"transit_mode,omitempty" jsonschema:"Optional transit modes, pipe-delimited"`
	TransitRoutingPreference string `json:"transit_routing_preference,omitempty" jsonschema:"Optional transit routing preference"`
	Avoid                    string `json:"avoid,omitempty" jsonschema:"Optional restrictions such as tolls, highways, ferries, or indoor"`
}

// distanceMatrixOutput is the normalized response returned to MCP clients.
type distanceMatrixOutput struct {
	Request              distanceMatrixRequest `json:"request"`
	Status               string                `json:"status"`
	ErrorMessage         string                `json:"error_message,omitempty"`
	OriginAddresses      []string              `json:"origin_addresses,omitempty"`
	DestinationAddresses []string              `json:"destination_addresses,omitempty"`
	Routes               []distanceMatrixRoute `json:"routes,omitempty"`
	Rows                 []distanceMatrixRow   `json:"rows,omitempty"`
}

// distanceMatrixRequest echoes the request after defaults are applied.
type distanceMatrixRequest struct {
	Origins                  string `json:"origins"`
	Destinations             string `json:"destinations"`
	Mode                     string `json:"mode"`
	Language                 string `json:"language,omitempty"`
	Region                   string `json:"region,omitempty"`
	Units                    string `json:"units,omitempty"`
	DepartureTime            string `json:"departure_time,omitempty"`
	ArrivalTime              string `json:"arrival_time,omitempty"`
	TrafficModel             string `json:"traffic_model,omitempty"`
	TransitMode              string `json:"transit_mode,omitempty"`
	TransitRoutingPreference string `json:"transit_routing_preference,omitempty"`
	Avoid                    string `json:"avoid,omitempty"`
}

// distanceMatrixRoute flattens one origin-destination pair for easier LLM use.
type distanceMatrixRoute struct {
	Origin            string       `json:"origin"`
	Destination       string       `json:"destination"`
	ElementStatus     string       `json:"element_status"`
	Distance          *googleValue `json:"distance,omitempty"`
	Duration          *googleValue `json:"duration,omitempty"`
	DurationInTraffic *googleValue `json:"duration_in_traffic,omitempty"`
	Fare              *googleFare  `json:"fare,omitempty"`
}

// distanceMatrixRow mirrors one Google response row.
type distanceMatrixRow struct {
	Elements []distanceMatrixElement `json:"elements"`
}

// distanceMatrixElement mirrors one Google response element.
type distanceMatrixElement struct {
	Status            string       `json:"status"`
	Distance          *googleValue `json:"distance,omitempty"`
	Duration          *googleValue `json:"duration,omitempty"`
	DurationInTraffic *googleValue `json:"duration_in_traffic,omitempty"`
	Fare              *googleFare  `json:"fare,omitempty"`
}

// googleValue captures Google's text and numeric value fields.
type googleValue struct {
	Text  string `json:"text"`
	Value int64  `json:"value"`
}

// googleFare captures Google's fare object for transit responses.
type googleFare struct {
	Currency string  `json:"currency"`
	Text     string  `json:"text"`
	Value    float64 `json:"value"`
}

type googleDistanceMatrixResponse struct {
	DestinationAddresses []string            `json:"destination_addresses"`
	ErrorMessage         string              `json:"error_message,omitempty"`
	OriginAddresses      []string            `json:"origin_addresses"`
	Rows                 []distanceMatrixRow `json:"rows"`
	Status               string              `json:"status"`
}

// distanceMatrixService holds upstream HTTP dependencies and request defaults.
type distanceMatrixService struct {
	apiKey     string
	baseURL    string
	httpClient *http.Client
}

// newDistanceMatrixService constructs the Google Distance Matrix integration.
//
// Args:
//
//	cfg: Runtime configuration used by the service.
//
// Returns:
//
//	A configured service for outbound Distance Matrix requests.
func newDistanceMatrixService(cfg runtimeConfig) *distanceMatrixService {
	return &distanceMatrixService{
		apiKey:  cfg.GoogleMapsAPIKey,
		baseURL: cfg.GoogleDistanceMatrixBaseURL,
		httpClient: &http.Client{
			Timeout: cfg.RequestTimeout,
		},
	}
}

// handleDistanceMatrix validates tool input, calls Google, and formats an MCP-friendly result.
//
// Args:
//
//	ctx: Request-scoped context from the MCP runtime.
//	req: Raw MCP tool call request metadata.
//	input: Parsed tool input arguments.
//
// Returns:
//
//	Tool result metadata, normalized structured output, and any tool-level error.
func (s *distanceMatrixService) handleDistanceMatrix(ctx context.Context, _ *mcp.CallToolRequest, input distanceMatrixInput) (*mcp.CallToolResult, distanceMatrixOutput, error) {
	output, err := s.fetchDistanceMatrix(ctx, input)
	if err != nil {
		return nil, distanceMatrixOutput{}, err
	}

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: summarizeRoutes(output)},
		},
	}, output, nil
}

// fetchDistanceMatrix executes the outbound Google request and normalizes the response.
//
// Args:
//
//	ctx: Request-scoped context used for upstream cancellation.
//	input: Tool input received from the MCP client.
//
// Returns:
//
//	A normalized Distance Matrix response or an error when validation or the upstream call fails.
func (s *distanceMatrixService) fetchDistanceMatrix(ctx context.Context, input distanceMatrixInput) (distanceMatrixOutput, error) {
	if err := validateInput(input); err != nil {
		return distanceMatrixOutput{}, err
	}

	requestEcho := distanceMatrixRequest{
		Origins:                  strings.TrimSpace(input.Origins),
		Destinations:             strings.TrimSpace(input.Destinations),
		Mode:                     normalizedMode(input.Mode),
		Language:                 strings.TrimSpace(input.Language),
		Region:                   strings.TrimSpace(input.Region),
		Units:                    strings.TrimSpace(input.Units),
		DepartureTime:            strings.TrimSpace(input.DepartureTime),
		ArrivalTime:              strings.TrimSpace(input.ArrivalTime),
		TrafficModel:             strings.TrimSpace(input.TrafficModel),
		TransitMode:              strings.TrimSpace(input.TransitMode),
		TransitRoutingPreference: strings.TrimSpace(input.TransitRoutingPreference),
		Avoid:                    strings.TrimSpace(input.Avoid),
	}

	httpRequest, err := s.newHTTPRequest(ctx, requestEcho)
	if err != nil {
		return distanceMatrixOutput{}, err
	}

	httpResponse, err := s.httpClient.Do(httpRequest)
	if err != nil {
		return distanceMatrixOutput{}, fmt.Errorf("calling Google Distance Matrix API: %w", err)
	}
	defer httpResponse.Body.Close()

	body, err := io.ReadAll(httpResponse.Body)
	if err != nil {
		return distanceMatrixOutput{}, fmt.Errorf("reading Google Distance Matrix response: %w", err)
	}

	if httpResponse.StatusCode != http.StatusOK {
		return distanceMatrixOutput{}, fmt.Errorf("Google Distance Matrix API returned HTTP %d: %s", httpResponse.StatusCode, strings.TrimSpace(string(body)))
	}

	var googleResponse googleDistanceMatrixResponse
	if err := json.Unmarshal(body, &googleResponse); err != nil {
		return distanceMatrixOutput{}, fmt.Errorf("decoding Google Distance Matrix response: %w", err)
	}

	return normalizeGoogleResponse(requestEcho, googleResponse), nil
}

// newHTTPRequest builds the upstream Google request with query parameters and credentials.
//
// Args:
//
//	ctx: Request-scoped context used for cancellation.
//	input: Validated request payload with defaults already applied.
//
// Returns:
//
//	A ready-to-send HTTP request or an error when the base URL is invalid.
func (s *distanceMatrixService) newHTTPRequest(ctx context.Context, input distanceMatrixRequest) (*http.Request, error) {
	endpoint, err := url.Parse(s.baseURL)
	if err != nil {
		return nil, fmt.Errorf("invalid Google Distance Matrix base URL: %w", err)
	}

	query := endpoint.Query()
	query.Set("origins", input.Origins)
	query.Set("destinations", input.Destinations)
	query.Set("mode", input.Mode)
	query.Set("key", s.apiKey)
	addQueryValue(query, "language", input.Language)
	addQueryValue(query, "region", input.Region)
	addQueryValue(query, "units", input.Units)
	addQueryValue(query, "departure_time", input.DepartureTime)
	addQueryValue(query, "arrival_time", input.ArrivalTime)
	addQueryValue(query, "traffic_model", input.TrafficModel)
	addQueryValue(query, "transit_mode", input.TransitMode)
	addQueryValue(query, "transit_routing_preference", input.TransitRoutingPreference)
	addQueryValue(query, "avoid", input.Avoid)
	endpoint.RawQuery = query.Encode()

	return http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
}

// validateInput applies the basic guardrails that are worth enforcing in the wrapper.
//
// Args:
//
//	input: Tool input received from the MCP client.
//
// Returns:
//
//	A validation error when the request is clearly invalid.
func validateInput(input distanceMatrixInput) error {
	if strings.TrimSpace(input.Origins) == "" {
		return errEmptyOrigins
	}
	if strings.TrimSpace(input.Destinations) == "" {
		return errEmptyDestinations
	}
	if strings.TrimSpace(input.ArrivalTime) != "" && strings.TrimSpace(input.DepartureTime) != "" {
		return errBothTimesSet
	}

	mode := normalizedMode(input.Mode)
	if !validModes[mode] {
		return fmt.Errorf("unsupported mode %q", input.Mode)
	}

	return nil
}

// normalizeGoogleResponse converts Google's nested matrix response into a flatter MCP-friendly shape.
//
// Args:
//
//	request: Normalized request details echoed back to the caller.
//	response: Parsed Google Distance Matrix response.
//
// Returns:
//
//	A normalized output value with flattened routes and original rows.
func normalizeGoogleResponse(request distanceMatrixRequest, response googleDistanceMatrixResponse) distanceMatrixOutput {
	output := distanceMatrixOutput{
		Request:              request,
		Status:               response.Status,
		ErrorMessage:         response.ErrorMessage,
		OriginAddresses:      response.OriginAddresses,
		DestinationAddresses: response.DestinationAddresses,
		Rows:                 response.Rows,
	}

	for originIndex, row := range response.Rows {
		origin := ""
		if originIndex < len(response.OriginAddresses) {
			origin = response.OriginAddresses[originIndex]
		}

		for destinationIndex, element := range row.Elements {
			destination := ""
			if destinationIndex < len(response.DestinationAddresses) {
				destination = response.DestinationAddresses[destinationIndex]
			}

			output.Routes = append(output.Routes, distanceMatrixRoute{
				Origin:            origin,
				Destination:       destination,
				ElementStatus:     element.Status,
				Distance:          element.Distance,
				Duration:          element.Duration,
				DurationInTraffic: element.DurationInTraffic,
				Fare:              element.Fare,
			})
		}
	}

	return output
}

// summarizeRoutes creates a compact text summary for MCP clients that prefer text content.
//
// Args:
//
//	output: Normalized tool output.
//
// Returns:
//
//	A short human-readable summary of the request outcome.
func summarizeRoutes(output distanceMatrixOutput) string {
	if output.Status != "OK" {
		if output.ErrorMessage != "" {
			return fmt.Sprintf("Google Distance Matrix status %s: %s", output.Status, output.ErrorMessage)
		}
		return fmt.Sprintf("Google Distance Matrix status %s", output.Status)
	}

	if len(output.Routes) == 0 {
		return "No routes were returned."
	}

	lines := make([]string, 0, len(output.Routes))
	for _, route := range output.Routes {
		parts := []string{
			fmt.Sprintf("%s -> %s", fallbackLabel(route.Origin, output.Request.Origins), fallbackLabel(route.Destination, output.Request.Destinations)),
			"status=" + route.ElementStatus,
		}
		if route.Distance != nil {
			parts = append(parts, "distance="+route.Distance.Text)
		}
		if route.Duration != nil {
			parts = append(parts, "duration="+route.Duration.Text)
		}
		if route.DurationInTraffic != nil {
			parts = append(parts, "duration_in_traffic="+route.DurationInTraffic.Text)
		}
		lines = append(lines, strings.Join(parts, ", "))
	}

	return strings.Join(lines, "\n")
}

// normalizedMode applies the default travel mode expected by the wrapper.
//
// Args:
//
//	mode: Raw mode string supplied by the caller.
//
// Returns:
//
//	A lowercase travel mode, defaulting to driving.
func normalizedMode(mode string) string {
	trimmed := strings.ToLower(strings.TrimSpace(mode))
	if trimmed == "" {
		return defaultMode
	}
	return trimmed
}

// addQueryValue sets a query parameter only when the value is non-empty.
//
// Args:
//
//	query: URL query values being assembled.
//	key: Query parameter name.
//	value: Parameter value to add.
//
// Returns:
//
//	Nothing.
func addQueryValue(query url.Values, key string, value string) {
	if strings.TrimSpace(value) != "" {
		query.Set(key, strings.TrimSpace(value))
	}
}

// fallbackLabel returns a fallback string when the preferred label is empty.
//
// Args:
//
//	value: Preferred display value.
//	fallback: Fallback string when the preferred value is empty.
//
// Returns:
//
//	A non-empty display label when possible.
func fallbackLabel(value string, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
