# Project Notes

## Why this shape

If the goal is fastest path to a maintainable MCP server, Go is the best balance:

- Python is fastest to prototype, but you usually end up with more runtime surface area and a fatter image.
- Go gives you a single binary, fast startup, easy containerization, and low operational overhead.
- Rust only makes sense if you already want Rust in the stack or you expect very high throughput and are willing to pay the complexity cost.

This implementation keeps the wrapper opinionated only where it helps:

- validates obviously bad requests
- applies the default `mode=driving`
- returns both flattened route summaries and the typed Google row data
- supports MCP over `stdio` and streamable HTTP in the same binary
