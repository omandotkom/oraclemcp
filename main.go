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

	// Tool: list-objects
	listObjectsTool := mcp.NewTool("list-objects",
		mcp.WithDescription("List all Oracle objects of a specific type. Valid types: PROCEDURE, FUNCTION, PACKAGE, PACKAGE BODY, TYPE, TYPE BODY, TRIGGER, VIEW, SEQUENCE, INDEX, SYNONYM, TABLE"),
		mcp.WithString("object_type",
			mcp.Required(),
			mcp.Description("The type of object to list (e.g., PROCEDURE, FUNCTION, PACKAGE, TYPE, TRIGGER, VIEW, SEQUENCE)"),
		),
		mcp.WithString("owner",
			mcp.Description("Optional: Filter by schema/owner name"),
		),
	)
	s.AddTool(listObjectsTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, ok := request.Params.Arguments.(map[string]interface{})
		if !ok {
			return mcp.NewToolResultError("arguments must be a map"), nil
		}

		objectType, ok := args["object_type"].(string)
		if !ok {
			return mcp.NewToolResultError("object_type argument must be a string"), nil
		}

		owner, _ := args["owner"].(string)

		query := `SELECT OWNER, OBJECT_NAME, OBJECT_TYPE, STATUS, CREATED, LAST_DDL_TIME
			FROM ALL_OBJECTS 
			WHERE OBJECT_TYPE = UPPER(:1)
			AND OWNER NOT IN ('SYS', 'SYSTEM', 'XDB', 'CTXSYS', 'MDSYS', 'OLAPSYS', 'ORDSYS', 
				'OUTLN', 'WMSYS', 'APPQOSSYS', 'DBSNMP', 'GSMADMIN_INTERNAL', 
				'ORDDATA', 'LBACSYS', 'DVSYS', 'OJVMSYS')`

		var rows *sql.Rows
		var err error

		if owner != "" {
			query += ` AND OWNER = UPPER(:2) ORDER BY OWNER, OBJECT_NAME`
			rows, err = db.QueryContext(ctx, query, objectType, owner)
		} else {
			query += ` ORDER BY OWNER, OBJECT_NAME`
			rows, err = db.QueryContext(ctx, query, objectType)
		}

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
			response += "\n\n[WARNING: Result truncated to first 1000 rows]"
		}
		return mcp.NewToolResultText(response), nil
	})

	// Tool: get-object-source
	getSourceTool := mcp.NewTool("get-object-source",
		mcp.WithDescription("Get the PL/SQL source code for a stored procedure, function, package, type, or trigger"),
		mcp.WithString("object_name",
			mcp.Required(),
			mcp.Description("The name of the object"),
		),
		mcp.WithString("object_type",
			mcp.Description("Optional: The type of object (PROCEDURE, FUNCTION, PACKAGE, PACKAGE BODY, TYPE, TYPE BODY, TRIGGER). If not specified, will return all matching sources."),
		),
		mcp.WithString("owner",
			mcp.Description("Optional: The schema/owner name"),
		),
	)
	s.AddTool(getSourceTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, ok := request.Params.Arguments.(map[string]interface{})
		if !ok {
			return mcp.NewToolResultError("arguments must be a map"), nil
		}

		objectName, ok := args["object_name"].(string)
		if !ok {
			return mcp.NewToolResultError("object_name argument must be a string"), nil
		}

		objectType, _ := args["object_type"].(string)
		owner, _ := args["owner"].(string)

		query := `SELECT OWNER, NAME, TYPE, LINE, TEXT 
			FROM ALL_SOURCE 
			WHERE NAME = UPPER(:1)`

		params := []interface{}{objectName}
		paramIdx := 2

		if objectType != "" {
			query += fmt.Sprintf(` AND TYPE = UPPER(:%d)`, paramIdx)
			params = append(params, objectType)
			paramIdx++
		}
		if owner != "" {
			query += fmt.Sprintf(` AND OWNER = UPPER(:%d)`, paramIdx)
			params = append(params, owner)
		}
		query += ` ORDER BY OWNER, TYPE, LINE`

		rows, err := db.QueryContext(ctx, query, params...)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Database error: %v", err)), nil
		}
		defer rows.Close()

		// Build source code grouped by owner and type
		type SourceKey struct {
			Owner string
			Type  string
		}
		sources := make(map[SourceKey][]string)
		var order []SourceKey

		for rows.Next() {
			var owner, name, objType, text string
			var line int
			if err := rows.Scan(&owner, &name, &objType, &line, &text); err != nil {
				continue
			}
			key := SourceKey{Owner: owner, Type: objType}
			if _, exists := sources[key]; !exists {
				order = append(order, key)
			}
			sources[key] = append(sources[key], text)
		}

		if len(sources) == 0 {
			return mcp.NewToolResultText(fmt.Sprintf("No source found for object '%s'", objectName)), nil
		}

		var result strings.Builder
		for _, key := range order {
			result.WriteString(fmt.Sprintf("=== %s.%s (%s) ===\n", key.Owner, objectName, key.Type))
			for _, line := range sources[key] {
				result.WriteString(line)
			}
			result.WriteString("\n\n")
		}

		return mcp.NewToolResultText(result.String()), nil
	})

	// Tool: list-jobs
	listJobsTool := mcp.NewTool("list-jobs",
		mcp.WithDescription("List all Oracle Scheduler jobs"),
		mcp.WithString("owner",
			mcp.Description("Optional: Filter by schema/owner name"),
		),
	)
	s.AddTool(listJobsTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var owner string
		if args, ok := request.Params.Arguments.(map[string]interface{}); ok && args != nil {
			owner, _ = args["owner"].(string)
		}

		query := `SELECT OWNER, JOB_NAME, JOB_TYPE, STATE, ENABLED, 
			START_DATE, REPEAT_INTERVAL, LAST_START_DATE, NEXT_RUN_DATE, RUN_COUNT, FAILURE_COUNT
			FROM ALL_SCHEDULER_JOBS
			WHERE OWNER NOT IN ('SYS', 'SYSTEM', 'EXFSYS', 'ORACLE_OCM')`

		var rows *sql.Rows
		var err error

		if owner != "" {
			query += ` AND OWNER = UPPER(:1) ORDER BY OWNER, JOB_NAME`
			rows, err = db.QueryContext(ctx, query, owner)
		} else {
			query += ` ORDER BY OWNER, JOB_NAME`
			rows, err = db.QueryContext(ctx, query)
		}

		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Database error: %v", err)), nil
		}
		defer rows.Close()

		results, _, err := rowsToJSONLimited(rows, 1000)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Error processing rows: %v", err)), nil
		}

		jsonBytes, _ := json.MarshalIndent(results, "", "  ")
		return mcp.NewToolResultText(string(jsonBytes)), nil
	})

	// Tool: get-job-details
	getJobDetailsTool := mcp.NewTool("get-job-details",
		mcp.WithDescription("Get detailed information about a specific Oracle Scheduler job including its action/procedure"),
		mcp.WithString("job_name",
			mcp.Required(),
			mcp.Description("The name of the job"),
		),
		mcp.WithString("owner",
			mcp.Description("Optional: The schema/owner name"),
		),
	)
	s.AddTool(getJobDetailsTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, ok := request.Params.Arguments.(map[string]interface{})
		if !ok {
			return mcp.NewToolResultError("arguments must be a map"), nil
		}

		jobName, ok := args["job_name"].(string)
		if !ok {
			return mcp.NewToolResultError("job_name argument must be a string"), nil
		}

		owner, _ := args["owner"].(string)

		query := `SELECT OWNER, JOB_NAME, JOB_TYPE, JOB_ACTION, JOB_CLASS, STATE, ENABLED,
			START_DATE, REPEAT_INTERVAL, END_DATE, LAST_START_DATE, LAST_RUN_DURATION,
			NEXT_RUN_DATE, RUN_COUNT, FAILURE_COUNT, MAX_RUNS, MAX_FAILURES,
			COMMENTS, AUTO_DROP, RESTARTABLE
			FROM ALL_SCHEDULER_JOBS
			WHERE JOB_NAME = UPPER(:1)`

		var rows *sql.Rows
		var err error

		if owner != "" {
			query += ` AND OWNER = UPPER(:2)`
			rows, err = db.QueryContext(ctx, query, jobName, owner)
		} else {
			rows, err = db.QueryContext(ctx, query, jobName)
		}

		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Database error: %v", err)), nil
		}
		defer rows.Close()

		results, _, err := rowsToJSONLimited(rows, 100)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Error processing rows: %v", err)), nil
		}

		if len(results) == 0 {
			return mcp.NewToolResultText(fmt.Sprintf("No job found with name '%s'", jobName)), nil
		}

		jsonBytes, _ := json.MarshalIndent(results, "", "  ")
		return mcp.NewToolResultText(string(jsonBytes)), nil
	})

	// Tool: list-dependencies
	listDependenciesTool := mcp.NewTool("list-dependencies",
		mcp.WithDescription("List all objects that a given object depends on (references) or objects that depend on it"),
		mcp.WithString("object_name",
			mcp.Required(),
			mcp.Description("The name of the object"),
		),
		mcp.WithString("direction",
			mcp.Description("Optional: 'uses' (what this object depends on) or 'used_by' (what depends on this object). Default: 'uses'"),
		),
		mcp.WithString("owner",
			mcp.Description("Optional: The schema/owner name"),
		),
	)
	s.AddTool(listDependenciesTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, ok := request.Params.Arguments.(map[string]interface{})
		if !ok {
			return mcp.NewToolResultError("arguments must be a map"), nil
		}

		objectName, ok := args["object_name"].(string)
		if !ok {
			return mcp.NewToolResultError("object_name argument must be a string"), nil
		}

		direction, _ := args["direction"].(string)
		if direction == "" {
			direction = "uses"
		}
		owner, _ := args["owner"].(string)

		var query string
		var params []interface{}

		if direction == "used_by" {
			// What objects depend ON this object
			query = `SELECT OWNER, NAME, TYPE, REFERENCED_OWNER, REFERENCED_NAME, REFERENCED_TYPE
				FROM ALL_DEPENDENCIES
				WHERE REFERENCED_NAME = UPPER(:1)`
			params = append(params, objectName)
			if owner != "" {
				query += ` AND REFERENCED_OWNER = UPPER(:2)`
				params = append(params, owner)
			}
		} else {
			// What this object depends on (uses)
			query = `SELECT OWNER, NAME, TYPE, REFERENCED_OWNER, REFERENCED_NAME, REFERENCED_TYPE
				FROM ALL_DEPENDENCIES
				WHERE NAME = UPPER(:1)`
			params = append(params, objectName)
			if owner != "" {
				query += ` AND OWNER = UPPER(:2)`
				params = append(params, owner)
			}
		}
		query += ` ORDER BY OWNER, NAME, TYPE`

		rows, err := db.QueryContext(ctx, query, params...)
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
			response += "\n\n[WARNING: Result truncated to first 1000 rows]"
		}
		return mcp.NewToolResultText(response), nil
	})

	// Tool: list-views
	listViewsTool := mcp.NewTool("list-views",
		mcp.WithDescription("List all views accessible to the current user"),
		mcp.WithString("owner",
			mcp.Description("Optional: Filter by schema/owner name"),
		),
	)
	s.AddTool(listViewsTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var owner string
		if args, ok := request.Params.Arguments.(map[string]interface{}); ok && args != nil {
			owner, _ = args["owner"].(string)
		}

		query := `SELECT OWNER, VIEW_NAME, TEXT_LENGTH, READ_ONLY
			FROM ALL_VIEWS
			WHERE OWNER NOT IN ('SYS', 'SYSTEM', 'XDB', 'CTXSYS', 'MDSYS', 'OLAPSYS', 'ORDSYS', 
				'OUTLN', 'WMSYS', 'APPQOSSYS', 'DBSNMP', 'GSMADMIN_INTERNAL', 
				'ORDDATA', 'LBACSYS', 'DVSYS', 'OJVMSYS')`

		var rows *sql.Rows
		var err error

		if owner != "" {
			query += ` AND OWNER = UPPER(:1) ORDER BY OWNER, VIEW_NAME`
			rows, err = db.QueryContext(ctx, query, owner)
		} else {
			query += ` ORDER BY OWNER, VIEW_NAME`
			rows, err = db.QueryContext(ctx, query)
		}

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
			response += "\n\n[WARNING: Result truncated to first 1000 rows]"
		}
		return mcp.NewToolResultText(response), nil
	})

	// Tool: get-view-definition
	getViewDefTool := mcp.NewTool("get-view-definition",
		mcp.WithDescription("Get the SQL definition of a view"),
		mcp.WithString("view_name",
			mcp.Required(),
			mcp.Description("The name of the view"),
		),
		mcp.WithString("owner",
			mcp.Description("Optional: The schema/owner name"),
		),
	)
	s.AddTool(getViewDefTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, ok := request.Params.Arguments.(map[string]interface{})
		if !ok {
			return mcp.NewToolResultError("arguments must be a map"), nil
		}

		viewName, ok := args["view_name"].(string)
		if !ok {
			return mcp.NewToolResultError("view_name argument must be a string"), nil
		}

		owner, _ := args["owner"].(string)

		query := `SELECT OWNER, VIEW_NAME, TEXT FROM ALL_VIEWS WHERE VIEW_NAME = UPPER(:1)`

		var rows *sql.Rows
		var err error

		if owner != "" {
			query += ` AND OWNER = UPPER(:2)`
			rows, err = db.QueryContext(ctx, query, viewName, owner)
		} else {
			rows, err = db.QueryContext(ctx, query, viewName)
		}

		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Database error: %v", err)), nil
		}
		defer rows.Close()

		var result strings.Builder
		for rows.Next() {
			var owner, name, text string
			if err := rows.Scan(&owner, &name, &text); err != nil {
				continue
			}
			result.WriteString(fmt.Sprintf("=== %s.%s ===\n", owner, name))
			result.WriteString(text)
			result.WriteString("\n\n")
		}

		if result.Len() == 0 {
			return mcp.NewToolResultText(fmt.Sprintf("No view found with name '%s'", viewName)), nil
		}

		return mcp.NewToolResultText(result.String()), nil
	})

	// Tool: list-indexes
	listIndexesTool := mcp.NewTool("list-indexes",
		mcp.WithDescription("List all indexes, optionally filtered by table name"),
		mcp.WithString("table_name",
			mcp.Description("Optional: Filter indexes for a specific table"),
		),
		mcp.WithString("owner",
			mcp.Description("Optional: Filter by schema/owner name"),
		),
	)
	s.AddTool(listIndexesTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var tableName, owner string
		if args, ok := request.Params.Arguments.(map[string]interface{}); ok && args != nil {
			tableName, _ = args["table_name"].(string)
			owner, _ = args["owner"].(string)
		}

		query := `SELECT OWNER, INDEX_NAME, INDEX_TYPE, TABLE_OWNER, TABLE_NAME, 
			UNIQUENESS, STATUS, TABLESPACE_NAME
			FROM ALL_INDEXES
			WHERE OWNER NOT IN ('SYS', 'SYSTEM', 'XDB', 'CTXSYS', 'MDSYS', 'OLAPSYS', 'ORDSYS', 
				'OUTLN', 'WMSYS', 'APPQOSSYS', 'DBSNMP', 'GSMADMIN_INTERNAL', 
				'ORDDATA', 'LBACSYS', 'DVSYS', 'OJVMSYS')`

		var params []interface{}
		paramIdx := 1

		if tableName != "" {
			query += fmt.Sprintf(` AND TABLE_NAME = UPPER(:%d)`, paramIdx)
			params = append(params, tableName)
			paramIdx++
		}
		if owner != "" {
			query += fmt.Sprintf(` AND OWNER = UPPER(:%d)`, paramIdx)
			params = append(params, owner)
		}
		query += ` ORDER BY OWNER, TABLE_NAME, INDEX_NAME`

		rows, err := db.QueryContext(ctx, query, params...)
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
			response += "\n\n[WARNING: Result truncated to first 1000 rows]"
		}
		return mcp.NewToolResultText(response), nil
	})

	// Tool: get-index-columns
	getIndexColsTool := mcp.NewTool("get-index-columns",
		mcp.WithDescription("Get the columns that make up an index"),
		mcp.WithString("index_name",
			mcp.Required(),
			mcp.Description("The name of the index"),
		),
		mcp.WithString("owner",
			mcp.Description("Optional: The schema/owner name"),
		),
	)
	s.AddTool(getIndexColsTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, ok := request.Params.Arguments.(map[string]interface{})
		if !ok {
			return mcp.NewToolResultError("arguments must be a map"), nil
		}

		indexName, ok := args["index_name"].(string)
		if !ok {
			return mcp.NewToolResultError("index_name argument must be a string"), nil
		}

		owner, _ := args["owner"].(string)

		query := `SELECT INDEX_OWNER, INDEX_NAME, TABLE_OWNER, TABLE_NAME, 
			COLUMN_NAME, COLUMN_POSITION, DESCEND
			FROM ALL_IND_COLUMNS
			WHERE INDEX_NAME = UPPER(:1)`

		var rows *sql.Rows
		var err error

		if owner != "" {
			query += ` AND INDEX_OWNER = UPPER(:2) ORDER BY COLUMN_POSITION`
			rows, err = db.QueryContext(ctx, query, indexName, owner)
		} else {
			query += ` ORDER BY INDEX_OWNER, COLUMN_POSITION`
			rows, err = db.QueryContext(ctx, query, indexName)
		}

		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Database error: %v", err)), nil
		}
		defer rows.Close()

		results, _, err := rowsToJSONLimited(rows, 100)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Error processing rows: %v", err)), nil
		}

		jsonBytes, _ := json.MarshalIndent(results, "", "  ")
		return mcp.NewToolResultText(string(jsonBytes)), nil
	})

	// Tool: list-sequences
	listSeqsTool := mcp.NewTool("list-sequences",
		mcp.WithDescription("List all sequences accessible to the current user"),
		mcp.WithString("owner",
			mcp.Description("Optional: Filter by schema/owner name"),
		),
	)
	s.AddTool(listSeqsTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var owner string
		if args, ok := request.Params.Arguments.(map[string]interface{}); ok && args != nil {
			owner, _ = args["owner"].(string)
		}

		query := `SELECT SEQUENCE_OWNER, SEQUENCE_NAME, MIN_VALUE, MAX_VALUE, 
			INCREMENT_BY, CYCLE_FLAG, ORDER_FLAG, CACHE_SIZE, LAST_NUMBER
			FROM ALL_SEQUENCES
			WHERE SEQUENCE_OWNER NOT IN ('SYS', 'SYSTEM', 'XDB', 'CTXSYS', 'MDSYS', 'OLAPSYS', 'ORDSYS', 
				'OUTLN', 'WMSYS', 'APPQOSSYS', 'DBSNMP', 'GSMADMIN_INTERNAL', 
				'ORDDATA', 'LBACSYS', 'DVSYS', 'OJVMSYS')`

		var rows *sql.Rows
		var err error

		if owner != "" {
			query += ` AND SEQUENCE_OWNER = UPPER(:1) ORDER BY SEQUENCE_OWNER, SEQUENCE_NAME`
			rows, err = db.QueryContext(ctx, query, owner)
		} else {
			query += ` ORDER BY SEQUENCE_OWNER, SEQUENCE_NAME`
			rows, err = db.QueryContext(ctx, query)
		}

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
			response += "\n\n[WARNING: Result truncated to first 1000 rows]"
		}
		return mcp.NewToolResultText(response), nil
	})

	// Tool: list-triggers
	listTriggersTool := mcp.NewTool("list-triggers",
		mcp.WithDescription("List all triggers, optionally filtered by table name"),
		mcp.WithString("table_name",
			mcp.Description("Optional: Filter triggers for a specific table"),
		),
		mcp.WithString("owner",
			mcp.Description("Optional: Filter by schema/owner name"),
		),
	)
	s.AddTool(listTriggersTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var tableName, owner string
		if args, ok := request.Params.Arguments.(map[string]interface{}); ok && args != nil {
			tableName, _ = args["table_name"].(string)
			owner, _ = args["owner"].(string)
		}

		query := `SELECT OWNER, TRIGGER_NAME, TRIGGER_TYPE, TRIGGERING_EVENT, 
			TABLE_OWNER, TABLE_NAME, STATUS, WHEN_CLAUSE
			FROM ALL_TRIGGERS
			WHERE OWNER NOT IN ('SYS', 'SYSTEM', 'XDB', 'CTXSYS', 'MDSYS', 'OLAPSYS', 'ORDSYS', 
				'OUTLN', 'WMSYS', 'APPQOSSYS', 'DBSNMP', 'GSMADMIN_INTERNAL', 
				'ORDDATA', 'LBACSYS', 'DVSYS', 'OJVMSYS')`

		var params []interface{}
		paramIdx := 1

		if tableName != "" {
			query += fmt.Sprintf(` AND TABLE_NAME = UPPER(:%d)`, paramIdx)
			params = append(params, tableName)
			paramIdx++
		}
		if owner != "" {
			query += fmt.Sprintf(` AND OWNER = UPPER(:%d)`, paramIdx)
			params = append(params, owner)
		}
		query += ` ORDER BY OWNER, TABLE_NAME, TRIGGER_NAME`

		rows, err := db.QueryContext(ctx, query, params...)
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
			response += "\n\n[WARNING: Result truncated to first 1000 rows]"
		}
		return mcp.NewToolResultText(response), nil
	})

	// Tool: list-constraints
	listConstraintsTool := mcp.NewTool("list-constraints",
		mcp.WithDescription("List all constraints for a table (primary key, foreign key, unique, check)"),
		mcp.WithString("table_name",
			mcp.Required(),
			mcp.Description("The name of the table"),
		),
		mcp.WithString("owner",
			mcp.Description("Optional: The schema/owner name"),
		),
	)
	s.AddTool(listConstraintsTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, ok := request.Params.Arguments.(map[string]interface{})
		if !ok {
			return mcp.NewToolResultError("arguments must be a map"), nil
		}

		tableName, ok := args["table_name"].(string)
		if !ok {
			return mcp.NewToolResultError("table_name argument must be a string"), nil
		}

		owner, _ := args["owner"].(string)

		query := `SELECT c.OWNER, c.CONSTRAINT_NAME, c.CONSTRAINT_TYPE, c.TABLE_NAME,
			c.SEARCH_CONDITION, c.R_OWNER, c.R_CONSTRAINT_NAME, c.STATUS, c.VALIDATED
			FROM ALL_CONSTRAINTS c
			WHERE c.TABLE_NAME = UPPER(:1)`

		var rows *sql.Rows
		var err error

		if owner != "" {
			query += ` AND c.OWNER = UPPER(:2) ORDER BY c.CONSTRAINT_TYPE, c.CONSTRAINT_NAME`
			rows, err = db.QueryContext(ctx, query, tableName, owner)
		} else {
			query += ` ORDER BY c.OWNER, c.CONSTRAINT_TYPE, c.CONSTRAINT_NAME`
			rows, err = db.QueryContext(ctx, query, tableName)
		}

		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Database error: %v", err)), nil
		}
		defer rows.Close()

		results, _, err := rowsToJSONLimited(rows, 500)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Error processing rows: %v", err)), nil
		}

		jsonBytes, _ := json.MarshalIndent(results, "", "  ")
		return mcp.NewToolResultText(string(jsonBytes)), nil
	})

	// Tool: list-synonyms
	listSynonymsTool := mcp.NewTool("list-synonyms",
		mcp.WithDescription("List all synonyms accessible to the current user"),
		mcp.WithString("owner",
			mcp.Description("Optional: Filter by schema/owner name. Use 'PUBLIC' for public synonyms."),
		),
	)
	s.AddTool(listSynonymsTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var owner string
		if args, ok := request.Params.Arguments.(map[string]interface{}); ok && args != nil {
			owner, _ = args["owner"].(string)
		}

		query := `SELECT OWNER, SYNONYM_NAME, TABLE_OWNER, TABLE_NAME, DB_LINK
			FROM ALL_SYNONYMS
			WHERE OWNER NOT IN ('SYS', 'SYSTEM', 'XDB', 'CTXSYS', 'MDSYS', 'OLAPSYS', 'ORDSYS', 
				'OUTLN', 'WMSYS', 'APPQOSSYS', 'DBSNMP', 'GSMADMIN_INTERNAL', 
				'ORDDATA', 'LBACSYS', 'DVSYS', 'OJVMSYS')`

		var rows *sql.Rows
		var err error

		if owner != "" {
			query += ` AND OWNER = UPPER(:1) ORDER BY OWNER, SYNONYM_NAME`
			rows, err = db.QueryContext(ctx, query, owner)
		} else {
			query += ` ORDER BY OWNER, SYNONYM_NAME`
			rows, err = db.QueryContext(ctx, query)
		}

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
			response += "\n\n[WARNING: Result truncated to first 1000 rows]"
		}
		return mcp.NewToolResultText(response), nil
	})

	// Tool: list-types
	listTypesTool := mcp.NewTool("list-types",
		mcp.WithDescription("List all user-defined types (object types, collection types, etc.)"),
		mcp.WithString("owner",
			mcp.Description("Optional: Filter by schema/owner name"),
		),
	)
	s.AddTool(listTypesTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var owner string
		if args, ok := request.Params.Arguments.(map[string]interface{}); ok && args != nil {
			owner, _ = args["owner"].(string)
		}

		query := `SELECT OWNER, TYPE_NAME, TYPECODE, ATTRIBUTES, METHODS, 
			PREDEFINED, INCOMPLETE, FINAL, INSTANTIABLE
			FROM ALL_TYPES
			WHERE OWNER NOT IN ('SYS', 'SYSTEM', 'XDB', 'CTXSYS', 'MDSYS', 'OLAPSYS', 'ORDSYS', 
				'OUTLN', 'WMSYS', 'APPQOSSYS', 'DBSNMP', 'GSMADMIN_INTERNAL', 
				'ORDDATA', 'LBACSYS', 'DVSYS', 'OJVMSYS', 'PUBLIC')`

		var rows *sql.Rows
		var err error

		if owner != "" {
			query += ` AND OWNER = UPPER(:1) ORDER BY OWNER, TYPE_NAME`
			rows, err = db.QueryContext(ctx, query, owner)
		} else {
			query += ` ORDER BY OWNER, TYPE_NAME`
			rows, err = db.QueryContext(ctx, query)
		}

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
			response += "\n\n[WARNING: Result truncated to first 1000 rows]"
		}
		return mcp.NewToolResultText(response), nil
	})

	// Tool: get-type-attributes
	getTypeAttrTool := mcp.NewTool("get-type-attributes",
		mcp.WithDescription("Get the attributes (fields) of a user-defined type"),
		mcp.WithString("type_name",
			mcp.Required(),
			mcp.Description("The name of the type"),
		),
		mcp.WithString("owner",
			mcp.Description("Optional: The schema/owner name"),
		),
	)
	s.AddTool(getTypeAttrTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, ok := request.Params.Arguments.(map[string]interface{})
		if !ok {
			return mcp.NewToolResultError("arguments must be a map"), nil
		}

		typeName, ok := args["type_name"].(string)
		if !ok {
			return mcp.NewToolResultError("type_name argument must be a string"), nil
		}

		owner, _ := args["owner"].(string)

		query := `SELECT OWNER, TYPE_NAME, ATTR_NAME, ATTR_TYPE_MOD, ATTR_TYPE_OWNER, 
			ATTR_TYPE_NAME, LENGTH, PRECISION, SCALE, ATTR_NO
			FROM ALL_TYPE_ATTRS
			WHERE TYPE_NAME = UPPER(:1)`

		var rows *sql.Rows
		var err error

		if owner != "" {
			query += ` AND OWNER = UPPER(:2) ORDER BY ATTR_NO`
			rows, err = db.QueryContext(ctx, query, typeName, owner)
		} else {
			query += ` ORDER BY OWNER, ATTR_NO`
			rows, err = db.QueryContext(ctx, query, typeName)
		}

		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Database error: %v", err)), nil
		}
		defer rows.Close()

		results, _, err := rowsToJSONLimited(rows, 500)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Error processing rows: %v", err)), nil
		}

		if len(results) == 0 {
			return mcp.NewToolResultText(fmt.Sprintf("No attributes found for type '%s'", typeName)), nil
		}

		jsonBytes, _ := json.MarshalIndent(results, "", "  ")
		return mcp.NewToolResultText(string(jsonBytes)), nil
	})

	// Tool: get-table-constraints-columns
	getConstraintColsTool := mcp.NewTool("get-constraint-columns",
		mcp.WithDescription("Get the columns that make up a constraint"),
		mcp.WithString("constraint_name",
			mcp.Required(),
			mcp.Description("The name of the constraint"),
		),
		mcp.WithString("owner",
			mcp.Description("Optional: The schema/owner name"),
		),
	)
	s.AddTool(getConstraintColsTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, ok := request.Params.Arguments.(map[string]interface{})
		if !ok {
			return mcp.NewToolResultError("arguments must be a map"), nil
		}

		constraintName, ok := args["constraint_name"].(string)
		if !ok {
			return mcp.NewToolResultError("constraint_name argument must be a string"), nil
		}

		owner, _ := args["owner"].(string)

		query := `SELECT OWNER, CONSTRAINT_NAME, TABLE_NAME, COLUMN_NAME, POSITION
			FROM ALL_CONS_COLUMNS
			WHERE CONSTRAINT_NAME = UPPER(:1)`

		var rows *sql.Rows
		var err error

		if owner != "" {
			query += ` AND OWNER = UPPER(:2) ORDER BY POSITION`
			rows, err = db.QueryContext(ctx, query, constraintName, owner)
		} else {
			query += ` ORDER BY OWNER, POSITION`
			rows, err = db.QueryContext(ctx, query, constraintName)
		}

		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Database error: %v", err)), nil
		}
		defer rows.Close()

		results, _, err := rowsToJSONLimited(rows, 100)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Error processing rows: %v", err)), nil
		}

		jsonBytes, _ := json.MarshalIndent(results, "", "  ")
		return mcp.NewToolResultText(string(jsonBytes)), nil
	})

	// Tool: describe-object
	describeObjTool := mcp.NewTool("describe-object",
		mcp.WithDescription("Get comprehensive information about any Oracle object (similar to SQL*Plus DESCRIBE command)"),
		mcp.WithString("object_name",
			mcp.Required(),
			mcp.Description("The name of the object to describe"),
		),
		mcp.WithString("owner",
			mcp.Description("Optional: The schema/owner name"),
		),
	)
	s.AddTool(describeObjTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, ok := request.Params.Arguments.(map[string]interface{})
		if !ok {
			return mcp.NewToolResultError("arguments must be a map"), nil
		}

		objectName, ok := args["object_name"].(string)
		if !ok {
			return mcp.NewToolResultError("object_name argument must be a string"), nil
		}

		owner, _ := args["owner"].(string)

		// First, find what type of object this is
		objQuery := `SELECT OWNER, OBJECT_NAME, OBJECT_TYPE, STATUS, CREATED, LAST_DDL_TIME
			FROM ALL_OBJECTS
			WHERE OBJECT_NAME = UPPER(:1)`

		var rows *sql.Rows
		var err error

		if owner != "" {
			objQuery += ` AND OWNER = UPPER(:2)`
			rows, err = db.QueryContext(ctx, objQuery, objectName, owner)
		} else {
			rows, err = db.QueryContext(ctx, objQuery, objectName)
		}

		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Database error: %v", err)), nil
		}
		defer rows.Close()

		results, _, err := rowsToJSONLimited(rows, 100)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Error processing rows: %v", err)), nil
		}

		if len(results) == 0 {
			return mcp.NewToolResultText(fmt.Sprintf("No object found with name '%s'", objectName)), nil
		}

		jsonBytes, _ := json.MarshalIndent(results, "", "  ")
		return mcp.NewToolResultText(string(jsonBytes)), nil
	})

	// Tool: search-source
	searchSourceTool := mcp.NewTool("search-source",
		mcp.WithDescription("Search for text within PL/SQL source code (procedures, functions, packages, triggers). Use this to find where a table, column, or variable is used."),
		mcp.WithString("search_text",
			mcp.Required(),
			mcp.Description("The text to search for in source code (case-insensitive)"),
		),
		mcp.WithString("object_type",
			mcp.Description("Optional: Filter by object type (PROCEDURE, FUNCTION, PACKAGE, PACKAGE BODY, TRIGGER, TYPE, TYPE BODY)"),
		),
		mcp.WithString("owner",
			mcp.Description("Optional: Filter by schema/owner name"),
		),
	)
	s.AddTool(searchSourceTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, ok := request.Params.Arguments.(map[string]interface{})
		if !ok {
			return mcp.NewToolResultError("arguments must be a map"), nil
		}

		searchText, ok := args["search_text"].(string)
		if !ok {
			return mcp.NewToolResultError("search_text argument must be a string"), nil
		}

		objectType, _ := args["object_type"].(string)
		owner, _ := args["owner"].(string)

		query := `SELECT DISTINCT OWNER, NAME, TYPE, LINE, TEXT
			FROM ALL_SOURCE
			WHERE UPPER(TEXT) LIKE UPPER('%' || :1 || '%')
			AND OWNER NOT IN ('SYS', 'SYSTEM', 'XDB', 'CTXSYS', 'MDSYS', 'OLAPSYS', 'ORDSYS', 
				'OUTLN', 'WMSYS', 'APPQOSSYS', 'DBSNMP', 'GSMADMIN_INTERNAL', 
				'ORDDATA', 'LBACSYS', 'DVSYS', 'OJVMSYS')`

		params := []interface{}{searchText}
		paramIdx := 2

		if objectType != "" {
			query += fmt.Sprintf(` AND TYPE = UPPER(:%d)`, paramIdx)
			params = append(params, objectType)
			paramIdx++
		}
		if owner != "" {
			query += fmt.Sprintf(` AND OWNER = UPPER(:%d)`, paramIdx)
			params = append(params, owner)
		}
		query += ` ORDER BY OWNER, NAME, TYPE, LINE`

		rows, err := db.QueryContext(ctx, query, params...)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Database error: %v", err)), nil
		}
		defer rows.Close()

		results, truncated, err := rowsToJSONLimited(rows, 500)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Error processing rows: %v", err)), nil
		}

		jsonBytes, _ := json.MarshalIndent(results, "", "  ")
		response := string(jsonBytes)
		if truncated {
			response += "\n\n[WARNING: Result truncated to first 500 matches. Please narrow your search.]"
		}
		return mcp.NewToolResultText(response), nil
	})

	// Tool: get-ddl
	getDDLTool := mcp.NewTool("get-ddl",
		mcp.WithDescription("Get the full SQL CREATE script (DDL) for any database object using DBMS_METADATA. Use this to see complete object definitions including storage parameters, partitions, or to recreate/migrate objects."),
		mcp.WithString("object_type",
			mcp.Required(),
			mcp.Description("The type of object (TABLE, INDEX, VIEW, SEQUENCE, TRIGGER, PROCEDURE, FUNCTION, PACKAGE, SYNONYM, TYPE)"),
		),
		mcp.WithString("object_name",
			mcp.Required(),
			mcp.Description("The name of the object"),
		),
		mcp.WithString("owner",
			mcp.Description("Optional: The schema/owner name. Defaults to current user."),
		),
	)
	s.AddTool(getDDLTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, ok := request.Params.Arguments.(map[string]interface{})
		if !ok {
			return mcp.NewToolResultError("arguments must be a map"), nil
		}

		objectType, ok := args["object_type"].(string)
		if !ok {
			return mcp.NewToolResultError("object_type argument must be a string"), nil
		}

		objectName, ok := args["object_name"].(string)
		if !ok {
			return mcp.NewToolResultError("object_name argument must be a string"), nil
		}

		owner, _ := args["owner"].(string)

		var query string
		var rows *sql.Rows
		var err error

		if owner != "" {
			query = `SELECT DBMS_METADATA.GET_DDL(UPPER(:1), UPPER(:2), UPPER(:3)) AS DDL FROM DUAL`
			rows, err = db.QueryContext(ctx, query, objectType, objectName, owner)
		} else {
			query = `SELECT DBMS_METADATA.GET_DDL(UPPER(:1), UPPER(:2)) AS DDL FROM DUAL`
			rows, err = db.QueryContext(ctx, query, objectType, objectName)
		}

		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Database error: %v. Check if object exists and you have privileges.", err)), nil
		}
		defer rows.Close()

		var ddl string
		if rows.Next() {
			if err := rows.Scan(&ddl); err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("Error reading DDL: %v", err)), nil
			}
		}

		if ddl == "" {
			return mcp.NewToolResultText(fmt.Sprintf("No DDL found for %s '%s'", objectType, objectName)), nil
		}

		return mcp.NewToolResultText(ddl), nil
	})

	// Tool: explain-plan
	explainPlanTool := mcp.NewTool("explain-plan",
		mcp.WithDescription("Get the execution plan for a SQL query without running it. Use this to analyze query performance and check if indexes are being used."),
		mcp.WithString("query",
			mcp.Required(),
			mcp.Description("The SQL query to analyze (SELECT, INSERT, UPDATE, DELETE)"),
		),
	)
	s.AddTool(explainPlanTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, ok := request.Params.Arguments.(map[string]interface{})
		if !ok {
			return mcp.NewToolResultError("arguments must be a map"), nil
		}

		query, ok := args["query"].(string)
		if !ok {
			return mcp.NewToolResultError("query argument must be a string"), nil
		}

		// Use EXPLAIN PLAN with a unique statement ID
		stmtID := fmt.Sprintf("MCP_%d", os.Getpid())

		// Clean up any previous plan with same ID
		_, _ = db.ExecContext(ctx, "DELETE FROM PLAN_TABLE WHERE STATEMENT_ID = :1", stmtID)

		// Generate explain plan
		explainSQL := fmt.Sprintf("EXPLAIN PLAN SET STATEMENT_ID = '%s' FOR %s", stmtID, query)
		_, err := db.ExecContext(ctx, explainSQL)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Error generating explain plan: %v", err)), nil
		}

		// Retrieve the plan using DBMS_XPLAN
		planQuery := `SELECT PLAN_TABLE_OUTPUT FROM TABLE(DBMS_XPLAN.DISPLAY('PLAN_TABLE', :1, 'TYPICAL'))`
		rows, err := db.QueryContext(ctx, planQuery, stmtID)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Error retrieving plan: %v", err)), nil
		}
		defer rows.Close()

		var planLines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				continue
			}
			planLines = append(planLines, line)
		}

		// Clean up
		_, _ = db.ExecContext(ctx, "DELETE FROM PLAN_TABLE WHERE STATEMENT_ID = :1", stmtID)

		if len(planLines) == 0 {
			return mcp.NewToolResultText("No execution plan generated"), nil
		}

		return mcp.NewToolResultText(strings.Join(planLines, "\n")), nil
	})

	// Tool: get-table-stats
	getTableStatsTool := mcp.NewTool("get-table-stats",
		mcp.WithDescription("Get optimizer statistics for a table including row count, last analyzed date, and size. Use this to check if statistics are up-to-date for query optimization."),
		mcp.WithString("table_name",
			mcp.Required(),
			mcp.Description("The name of the table"),
		),
		mcp.WithString("owner",
			mcp.Description("Optional: The schema/owner name"),
		),
	)
	s.AddTool(getTableStatsTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, ok := request.Params.Arguments.(map[string]interface{})
		if !ok {
			return mcp.NewToolResultError("arguments must be a map"), nil
		}

		tableName, ok := args["table_name"].(string)
		if !ok {
			return mcp.NewToolResultError("table_name argument must be a string"), nil
		}

		owner, _ := args["owner"].(string)

		query := `SELECT t.OWNER, t.TABLE_NAME, t.NUM_ROWS, t.BLOCKS, t.AVG_ROW_LEN,
			t.LAST_ANALYZED, t.PARTITIONED, t.TEMPORARY, t.COMPRESSION,
			t.TABLESPACE_NAME, t.STATUS
			FROM ALL_TABLES t
			WHERE t.TABLE_NAME = UPPER(:1)`

		var rows *sql.Rows
		var err error

		if owner != "" {
			query += ` AND t.OWNER = UPPER(:2)`
			rows, err = db.QueryContext(ctx, query, tableName, owner)
		} else {
			rows, err = db.QueryContext(ctx, query, tableName)
		}

		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Database error: %v", err)), nil
		}
		defer rows.Close()

		results, _, err := rowsToJSONLimited(rows, 100)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Error processing rows: %v", err)), nil
		}

		if len(results) == 0 {
			return mcp.NewToolResultText(fmt.Sprintf("No statistics found for table '%s'", tableName)), nil
		}

		jsonBytes, _ := json.MarshalIndent(results, "", "  ")
		return mcp.NewToolResultText(string(jsonBytes)), nil
	})

	// Tool: list-invalid-objects
	listInvalidObjectsTool := mcp.NewTool("list-invalid-objects",
		mcp.WithDescription("List all database objects with INVALID status that need to be recompiled. Objects become invalid after DDL changes to dependent objects."),
		mcp.WithString("owner",
			mcp.Description("Optional: Filter by schema/owner name"),
		),
		mcp.WithString("object_type",
			mcp.Description("Optional: Filter by object type (PROCEDURE, FUNCTION, PACKAGE, PACKAGE BODY, VIEW, TRIGGER, TYPE)"),
		),
	)
	s.AddTool(listInvalidObjectsTool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var owner, objectType string
		if args, ok := request.Params.Arguments.(map[string]interface{}); ok && args != nil {
			owner, _ = args["owner"].(string)
			objectType, _ = args["object_type"].(string)
		}

		query := `SELECT OWNER, OBJECT_NAME, OBJECT_TYPE, CREATED, LAST_DDL_TIME
			FROM ALL_OBJECTS
			WHERE STATUS = 'INVALID'
			AND OWNER NOT IN ('SYS', 'SYSTEM', 'XDB', 'CTXSYS', 'MDSYS', 'OLAPSYS', 'ORDSYS', 
				'OUTLN', 'WMSYS', 'APPQOSSYS', 'DBSNMP', 'GSMADMIN_INTERNAL', 
				'ORDDATA', 'LBACSYS', 'DVSYS', 'OJVMSYS')`

		var params []interface{}
		paramIdx := 1

		if owner != "" {
			query += fmt.Sprintf(` AND OWNER = UPPER(:%d)`, paramIdx)
			params = append(params, owner)
			paramIdx++
		}
		if objectType != "" {
			query += fmt.Sprintf(` AND OBJECT_TYPE = UPPER(:%d)`, paramIdx)
			params = append(params, objectType)
		}
		query += ` ORDER BY OWNER, OBJECT_TYPE, OBJECT_NAME`

		rows, err := db.QueryContext(ctx, query, params...)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Database error: %v", err)), nil
		}
		defer rows.Close()

		results, truncated, err := rowsToJSONLimited(rows, 1000)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Error processing rows: %v", err)), nil
		}

		if len(results) == 0 {
			return mcp.NewToolResultText("No invalid objects found. All objects are valid."), nil
		}

		jsonBytes, _ := json.MarshalIndent(results, "", "  ")
		response := string(jsonBytes)
		if truncated {
			response += "\n\n[WARNING: Result truncated to first 1000 rows]"
		}
		return mcp.NewToolResultText(response), nil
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
