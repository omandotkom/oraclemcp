@echo off
REM ============================================
REM Oracle MCP Server - Build Script
REM ============================================

echo.
echo ============================================
echo   Building Oracle MCP Server...
echo ============================================
echo.

REM Run go build
go build -o mcp_oracle.exe .

REM Check if build was successful
if %ERRORLEVEL% EQU 0 (
    echo.
    echo ============================================
    echo   BUILD SUCCESSFUL!
    echo ============================================
    echo   Output: mcp_oracle.exe
    echo ============================================
    echo.
) else (
    echo.
    echo ============================================
    echo   BUILD FAILED!
    echo   Error code: %ERRORLEVEL%
    echo ============================================
    echo.
)

REM Pause before closing
pause
