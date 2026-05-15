# Distance Matrix MCP Server

Small Go MCP server that wraps the Google Maps Distance Matrix API. It is designed to stay thin:

- one MCP tool: `distance_matrix`
- one required secret: `GOOGLE_MAPS_API_KEY`
- one code path for Google integration
- two transport modes:
  - `stdio` for local MCP hosts
  - streamable HTTP for containerized or remote MCP deployment

## Example Distance Matrix Call
```bash
https://maps.googleapis.com/maps/api/distancematrix/json
  ?origins=Baltimore,MD
  &destinations=Washington,DC
  &mode=driving
  &key=YOUR_API_KEY
```

## Tool contract

Tool name: `distance_matrix`

Required inputs:

- `origins`
- `destinations`

Optional inputs:

- `mode`
- `language`
- `region`
- `units`
- `departure_time`
- `arrival_time`
- `traffic_model`
- `transit_mode`
- `transit_routing_preference`
- `avoid`

The tool returns:

- `request`: normalized input after defaults are applied
- `status`: top-level Google API status
- `error_message`: Google error text when present
- `origin_addresses`
- `destination_addresses`
- `routes`: flattened origin/destination pairs
- `rows`: typed row/element data close to the original Google response

## Dependency surface

External Go dependency:

- `github.com/modelcontextprotocol/go-sdk`

Everything else is standard library:

- `net/http`
- `encoding/json`
- `flag`
- `context`

That is the main reason Go is attractive here. There is no extra web framework and no second adapter layer.

## Local build

Go 1.25+ is required because the current official MCP Go SDK targets supported modern Go releases.

```bash
go build -o distance-matrix-mcp
```

Run as a local `stdio` MCP server:

```bash
export GOOGLE_MAPS_API_KEY=your_api_key
./distance-matrix-mcp
```

Run as a streamable HTTP MCP server:

```bash
export GOOGLE_MAPS_API_KEY=your_api_key
./distance-matrix-mcp -transport=http -http-addr=:8080
```

Health check:

```bash
curl http://localhost:8080/healthz
```

## Docker

Build:

```bash
docker build -t distance-matrix-mcp .
```

Run as a remote MCP server over HTTP:

```bash
docker run --rm -p 8080:8080 \
  -e GOOGLE_MAPS_API_KEY=your_api_key \
  distance-matrix-mcp
```

The container defaults to:

- `MCP_TRANSPORT=http`
- `MCP_HTTP_ADDR=:8080`
- `MCP_HTTP_PATH=/mcp`
- `MCP_HTTP_STATELESS=true`

If you want to run the container as a local `stdio` MCP process instead:

```bash
docker run --rm -i \
  -e GOOGLE_MAPS_API_KEY=your_api_key \
  -e MCP_TRANSPORT=stdio \
  distance-matrix-mcp
```

## Environment variables

- `GOOGLE_MAPS_API_KEY`: required Google Maps API key
- `GOOGLE_DISTANCE_MATRIX_BASE_URL`: optional override for the upstream endpoint
- `GOOGLE_DISTANCE_MATRIX_TIMEOUT`: optional timeout like `10s`
- `MCP_TRANSPORT`: `http` or `stdio`
- `MCP_HTTP_ADDR`: HTTP listen address in HTTP mode
- `MCP_HTTP_PATH`: MCP endpoint path in HTTP mode
- `MCP_HTTP_STATELESS`: `true` or `false`
- `MCP_HTTP_JSON_RESPONSE`: `true` for JSON responses instead of SSE

The binary default is `stdio`. The Docker image overrides that with `MCP_TRANSPORT=http`.

All of these can also be set via flags.

## Example MCP call

Example tool arguments:

```json
{
  "origins": "Baltimore,MD",
  "destinations": "Washington,DC",
  "mode": "driving"
}
```

Example response shape:

```json
{
  "request": {
    "origins": "Baltimore,MD",
    "destinations": "Washington,DC",
    "mode": "driving"
  },
  "status": "OK",
  "origin_addresses": ["Baltimore, MD, USA"],
  "destination_addresses": ["Washington, DC, USA"],
  "routes": [
    {
      "origin": "Baltimore, MD, USA",
      "destination": "Washington, DC, USA",
      "element_status": "OK",
      "distance": {"text": "39.7 mi", "value": 63874},
      "duration": {"text": "58 mins", "value": 3480}
    }
  ],
  "rows": [
    {
      "elements": [
        {
          "status": "OK",
          "distance": {"text": "39.7 mi", "value": 63874},
          "duration": {"text": "58 mins", "value": 3480}
        }
      ]
    }
  ]
}
```
