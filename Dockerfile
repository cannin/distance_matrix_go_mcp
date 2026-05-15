FROM golang:1.25 AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/distance-matrix-mcp .

FROM gcr.io/distroless/static-debian12

COPY --from=builder /out/distance-matrix-mcp /distance-matrix-mcp

ENV GOOGLE_MAPS_API_KEY=""
ENV MCP_TRANSPORT="http"
ENV MCP_HTTP_ADDR=":8080"
ENV MCP_HTTP_PATH="/mcp"
ENV MCP_HTTP_STATELESS="true"

EXPOSE 8080

ENTRYPOINT ["/distance-matrix-mcp"]
