# Oracle MCP Server (Go)

This is a Model Context Protocol (MCP) server for Oracle databases, written in Go. It allows LLMs (like Claude) to interact with your Oracle database to inspect schemas and execute read-only queries.

It uses the standard **Stdio** transport, meaning it is designed to be run directly by an MCP client (like Claude Desktop or an MCP-enabled IDE extension).

## Features

*   **Tools:**
    *   `sql-select`: Execute arbitrary `SELECT` queries.
    *   `list-tables`: List all accessible tables.
    *   `get-table-schema`: Get column definitions for a specific table.

## Prerequisites

*   **Go (1.18+):** To build the application.
*   **Oracle Database:** Access to an Oracle instance.
*   **No Instant Client Required:** Uses `go-ora`, a pure Go driver.

## Configuration

The application requires the following environment variables:

*   `ORACLE_USER`: Database username.
*   `ORACLE_PASSWORD`: Database password.
*   `ORACLE_CONNECT_STRING`: `host:port/service_name`.

## Building

```bash
go build -o mcp_oracle.exe .
```

## Usage with Claude Desktop

To use this with the Claude Desktop app, add the following to your configuration file (typically `%APPDATA%\Claude\claude_desktop_config.json` on Windows):

```json
{
  "mcpServers": {
    "oracle": {
      "command": "c:/path/to/your/mcp_oracle.exe",
      "env": {
        "ORACLE_USER": "your_user",
        "ORACLE_PASSWORD": "your_password",
        "ORACLE_CONNECT_STRING": "localhost:1521/XEPDB1"
      }
    }
  }
}
```

Make sure to replace the paths and credentials with your actual values.

## Usage with VS Code (Extension)

If you are developing a VS Code extension that acts as an MCP client:

1.  Spawn the `mcp_oracle.exe` process.
2.  Set the environment variables in the process options.
3.  Communicate via `stdin` and `stdout` using the MCP JSON-RPC protocol.

## Manual Testing (CLI)

You can verify the server starts by running it, but it will hang waiting for JSON-RPC input on stdin.

```powershell
$env:ORACLE_USER="user"
$env:ORACLE_PASSWORD="password"
$env:ORACLE_CONNECT_STRING="localhost:1521/xe"
.\mcp_oracle.exe
```