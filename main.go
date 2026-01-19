package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	_ "github.com/sijms/go-ora/v2"
)

var db *sql.DB

func main() {
	// 1. Load Configuration
	cfg, err := LoadConfig()
	if err != nil {
		log.Fatalf("Error loading configuration: %v", err)
	}

	// 2. Initialize Database
	if err := initDB(cfg); err != nil {
		log.Fatalf("Error initializing database: %v", err)
	}
	defer db.Close()

	// 3. Create MCP Server
	s := server.NewMCPServer(
		"Oracle MCP Server",
		"1.0.0",
		server.WithLogging(),
	)

	// 4. Register Tools

	// Tool: sql-select
	selectTool := mcp.NewTool("sql-select",
		mcp.WithDescription("Execute a SELECT SQL query against the Oracle database. Queries are limited to 1000 rows."),
		mcp.WithString("query",
			mcp.Required(),
			mcp.Description("The SQL query to execute (SELECT or WITH ...)"),
		),
	)
	s.AddTool(selectTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, ok := request.Params.Arguments.(map[string]interface{})
		if !ok {
			return mcp.NewToolResultError("arguments must be a map"), nil
		}
		
		query, ok := args["query"].(string)
		if !ok {
			return mcp.NewToolResultError("query argument must be a string"), nil
		}

		trimmedQuery := strings.TrimSpace(query)
		upperQuery := strings.ToUpper(trimmedQuery)
		if trimmedQuery == "" {
			return mcp.NewToolResultError("query cannot be empty"), nil
		}
		
		// Allow SELECT and WITH (Common Table Expressions)
		if !strings.HasPrefix(upperQuery, "SELECT") && !strings.HasPrefix(upperQuery, "WITH") {
			return mcp.NewToolResultError("Only SELECT or WITH queries are allowed"), nil
		}

		rows, err := db.QueryContext(ctx, query)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Database error: %v", err)), nil
		}
		defer rows.Close()

		results, truncated, err := rowsToJSONLimited(rows, 1000)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Error processing rows: %v", err)), nil
		}

		jsonBytes, _ := json.MarshalIndent(results, "", "  ")
		response := string(jsonBytes)
		
		if truncated {
			response += "\n\n[WARNING: Result truncated to first 1000 rows for performance]"
		}

		return mcp.NewToolResultText(response), nil
	})

	// Tool: list-tables
	listTablesTool := mcp.NewTool("list-tables",
		mcp.WithDescription("List all tables accessible to the current user (excluding system tables)"),
	)
	s.AddTool(listTablesTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		// Filter out common Oracle system schemas to reduce noise
		query := `
			SELECT OWNER, TABLE_NAME 
			FROM ALL_TABLES 
			WHERE OWNER NOT IN (
				'SYS', 'SYSTEM', 'XDB', 'CTXSYS', 'MDSYS', 'OLAPSYS', 'ORDSYS', 
				'OUTLN', 'WMSYS', 'APPQOSSYS', 'DBSNMP', 'GSMADMIN_INTERNAL', 
				'ORDDATA', 'LBACSYS', 'DVSYS', 'OJVMSYS'
			)
			ORDER BY OWNER, TABLE_NAME
		`
		rows, err := db.QueryContext(ctx, query)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Database error: %v", err)), nil
		}
		defer rows.Close()

		var tables []string
		for rows.Next() {
			var owner, name string
			if err := rows.Scan(&owner, &name); err != nil {
				continue
			}
			tables = append(tables, fmt.Sprintf("%s.%s", owner, name))
		}
		
		finalText := strings.Join(tables, "\n")
		return mcp.NewToolResultText(finalText), nil
	})

	// Tool: get-table-schema
	schemaTool := mcp.NewTool("get-table-schema",
		mcp.WithDescription("Get the schema (column definitions) for a specific table"),
		mcp.WithString("table_name",
			mcp.Required(),
			mcp.Description("The name of the table"),
		),
	)
	s.AddTool(schemaTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, ok := request.Params.Arguments.(map[string]interface{})
		if !ok {
			return mcp.NewToolResultError("arguments must be a map"), nil
		}

		tableName, ok := args["table_name"].(string)
		if !ok {
			return mcp.NewToolResultError("table_name argument must be a string"), nil
		}

		// Included OWNER in selection and sorting to handle duplicate table names in different schemas
		query := `SELECT OWNER, COLUMN_NAME, DATA_TYPE, DATA_LENGTH, NULLABLE 
			FROM ALL_TAB_COLUMNS 
			WHERE TABLE_NAME = UPPER(:1) 
			ORDER BY OWNER, COLUMN_ID`
		
		rows, err := db.QueryContext(ctx, query, tableName)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Database error: %v", err)), nil
		}
		defer rows.Close()

		results, _, err := rowsToJSONLimited(rows, 5000) // Higher limit for schema
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Error processing rows: %v", err)), nil
		}
		
		if len(results) == 0 {
			return mcp.NewToolResultText(fmt.Sprintf("No columns found for table '%s'. Check if table exists.", tableName)), nil
		}

		jsonBytes, _ := json.MarshalIndent(results, "", "  ")
		return mcp.NewToolResultText(string(jsonBytes)), nil
	})

	// 5. Start Server (Stdio)
	stdioServer := server.NewStdioServer(s)
	if err := stdioServer.Listen(context.Background(), os.Stdin, os.Stdout); err != nil {
		log.Printf("Server error: %v", err)
	}
}

// Helper: Database Initialization
func initDB(cfg *Config) error {
	connStr := fmt.Sprintf("oracle://%s:%s@%s", cfg.OracleUser, cfg.OraclePassword, cfg.OracleConnectString)
	var err error
	db, err = sql.Open("oracle", connStr)
	if err != nil {
		return err
	}
	return db.Ping()
}

// Helper: Convert sql.Rows to []map[string]interface{} with a hard limit
func rowsToJSONLimited(rows *sql.Rows, limit int) ([]map[string]interface{}, bool, error) {
	columns, err := rows.Columns()
	if err != nil {
		return nil, false, err
	}

	var results []map[string]interface{}
	count := 0
	truncated := false

	for rows.Next() {
		count++
		if count > limit {
			truncated = true
			break
		}

		values := make([]interface{}, len(columns))
		valuePtrs := make([]interface{}, len(columns))
		for i := range values {
			valuePtrs[i] = &values[i]
		}

		if err := rows.Scan(valuePtrs...); err != nil {
			return nil, false, err
		}

		rowMap := make(map[string]interface{})
		for i, colName := range columns {
			val := values[i]
			if val != nil {
				if v, ok := val.([]byte); ok {
					rowMap[colName] = string(v)
				} else {
					rowMap[colName] = val
				}
			} else {
				rowMap[colName] = nil
			}
		}
		results = append(results, rowMap)
	}
	return results, truncated, nil
}