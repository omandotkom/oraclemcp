# ============================================
# Oracle MCP Server - Build Script (PowerShell)
# ============================================

Write-Host ""
Write-Host "============================================" -ForegroundColor Cyan
Write-Host "  Building Oracle MCP Server..." -ForegroundColor Cyan
Write-Host "============================================" -ForegroundColor Cyan
Write-Host ""

# Run go build
$buildResult = $null
try {
    go build -o mcp_oracle.exe . 2>&1 | Tee-Object -Variable buildOutput
    $buildResult = $LASTEXITCODE
}
catch {
    Write-Host "Exception occurred: $_" -ForegroundColor Red
    $buildResult = 1
}

# Display build output if any
if ($buildOutput) {
    Write-Host $buildOutput
}

# Check if build was successful
if ($buildResult -eq 0) {
    Write-Host ""
    Write-Host "============================================" -ForegroundColor Green
    Write-Host "  BUILD SUCCESSFUL!" -ForegroundColor Green
    Write-Host "============================================" -ForegroundColor Green
    Write-Host "  Output: mcp_oracle.exe" -ForegroundColor Green
    
    # Show file info
    $fileInfo = Get-Item "mcp_oracle.exe" -ErrorAction SilentlyContinue
    if ($fileInfo) {
        Write-Host "  Size: $([math]::Round($fileInfo.Length / 1MB, 2)) MB" -ForegroundColor Green
        Write-Host "  Modified: $($fileInfo.LastWriteTime)" -ForegroundColor Green
    }
    Write-Host "============================================" -ForegroundColor Green
    Write-Host ""
}
else {
    Write-Host ""
    Write-Host "============================================" -ForegroundColor Red
    Write-Host "  BUILD FAILED!" -ForegroundColor Red
    Write-Host "  Exit code: $buildResult" -ForegroundColor Red
    Write-Host "============================================" -ForegroundColor Red
    Write-Host ""
}

# Pause before closing - works both in ISE and console
Write-Host "Press any key to continue..." -ForegroundColor Yellow
if ($Host.Name -eq "ConsoleHost") {
    $null = $Host.UI.RawUI.ReadKey("NoEcho,IncludeKeyDown")
}
else {
    Read-Host "Press Enter to continue"
}
