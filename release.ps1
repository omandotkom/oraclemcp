# ============================================
# Oracle MCP Server - Build & Release Script
# ============================================
# This script builds the executable and creates a GitHub release
# Prerequisites: Go, Git, and GitHub CLI (gh) must be installed and authenticated
#
# Usage:
#   .\release.ps1                    # Interactive mode - prompts for version
#   .\release.ps1 -Version "v1.2.0"  # Specify version directly
#   .\release.ps1 -Version "v1.2.0" -Draft  # Create as draft release
# ============================================

param(
    [string]$Version = "",
    [switch]$Draft = $false,
    [switch]$SkipBuild = $false
)

$ErrorActionPreference = "Stop"

function Write-ColorOutput($message, $color = "White") {
    Write-Host $message -ForegroundColor $color
}

function Get-LatestTag {
    try {
        $tag = git describe --tags --abbrev=0 2>$null
        return $tag
    }
    catch {
        return $null
    }
}

# ============================================
# Header
# ============================================
Write-Host ""
Write-ColorOutput "============================================" "Cyan"
Write-ColorOutput "  Oracle MCP Server - Build & Release" "Cyan"
Write-ColorOutput "============================================" "Cyan"
Write-Host ""

# ============================================
# Check Prerequisites
# ============================================
Write-ColorOutput "Checking prerequisites..." "Yellow"

# Check Go
if (-not (Get-Command "go" -ErrorAction SilentlyContinue)) {
    Write-ColorOutput "ERROR: Go is not installed or not in PATH" "Red"
    exit 1
}
Write-ColorOutput "  ✓ Go is installed" "Green"

# Check Git
if (-not (Get-Command "git" -ErrorAction SilentlyContinue)) {
    Write-ColorOutput "ERROR: Git is not installed or not in PATH" "Red"
    exit 1
}
Write-ColorOutput "  ✓ Git is installed" "Green"

# Check GitHub CLI
if (-not (Get-Command "gh" -ErrorAction SilentlyContinue)) {
    Write-ColorOutput "ERROR: GitHub CLI (gh) is not installed or not in PATH" "Red"
    Write-ColorOutput "  Install from: https://cli.github.com/" "Yellow"
    exit 1
}
Write-ColorOutput "  ✓ GitHub CLI is installed" "Green"

# Check gh auth status
$ghAuthStatus = gh auth status 2>&1
if ($LASTEXITCODE -ne 0) {
    Write-ColorOutput "ERROR: GitHub CLI is not authenticated" "Red"
    Write-ColorOutput "  Run: gh auth login" "Yellow"
    exit 1
}
Write-ColorOutput "  ✓ GitHub CLI is authenticated" "Green"

Write-Host ""

# ============================================
# Determine Version
# ============================================
$latestTag = Get-LatestTag
if ($latestTag) {
    Write-ColorOutput "Latest tag: $latestTag" "Cyan"
}
else {
    Write-ColorOutput "No previous tags found" "Yellow"
}

if (-not $Version) {
    $suggestedVersion = "v1.0.0"
    if ($latestTag -match "v(\d+)\.(\d+)\.(\d+)") {
        $major = [int]$Matches[1]
        $minor = [int]$Matches[2]
        $patch = [int]$Matches[3] + 1
        $suggestedVersion = "v$major.$minor.$patch"
    }
    
    $Version = Read-Host "Enter version tag (suggested: $suggestedVersion)"
    if (-not $Version) {
        $Version = $suggestedVersion
    }
}

# Validate version format
if ($Version -notmatch "^v?\d+\.\d+\.\d+") {
    Write-ColorOutput "ERROR: Invalid version format. Use semantic versioning (e.g., v1.0.0)" "Red"
    exit 1
}

# Ensure version starts with 'v'
if (-not $Version.StartsWith("v")) {
    $Version = "v$Version"
}

Write-ColorOutput "Release version: $Version" "Cyan"
Write-Host ""

# ============================================
# Build
# ============================================
if (-not $SkipBuild) {
    Write-ColorOutput "Building executable..." "Yellow"
    
    # Build for Windows
    $env:GOOS = "windows"
    $env:GOARCH = "amd64"
    go build -ldflags "-s -w" -o mcp_oracle.exe .
    
    if ($LASTEXITCODE -ne 0) {
        Write-ColorOutput "ERROR: Build failed!" "Red"
        exit 1
    }
    
    $fileInfo = Get-Item "mcp_oracle.exe"
    Write-ColorOutput "  ✓ Build successful: mcp_oracle.exe ($([math]::Round($fileInfo.Length / 1MB, 2)) MB)" "Green"
}
else {
    Write-ColorOutput "Skipping build (using existing executable)" "Yellow"
    if (-not (Test-Path "mcp_oracle.exe")) {
        Write-ColorOutput "ERROR: mcp_oracle.exe not found!" "Red"
        exit 1
    }
}

Write-Host ""

# ============================================
# Git Operations
# ============================================
Write-ColorOutput "Preparing Git..." "Yellow"

# Check for uncommitted changes
$gitStatus = git status --porcelain
if ($gitStatus) {
    Write-ColorOutput "WARNING: You have uncommitted changes:" "Yellow"
    Write-Host $gitStatus
    $continue = Read-Host "Continue anyway? (y/N)"
    if ($continue -ne "y" -and $continue -ne "Y") {
        Write-ColorOutput "Aborted." "Red"
        exit 1
    }
}

# Create and push tag
Write-ColorOutput "Creating tag $Version..." "Yellow"
git tag -a $Version -m "Release $Version" 2>&1
if ($LASTEXITCODE -ne 0) {
    # Tag might already exist
    $overwrite = Read-Host "Tag $Version already exists. Overwrite? (y/N)"
    if ($overwrite -eq "y" -or $overwrite -eq "Y") {
        git tag -d $Version 2>&1
        git push origin :refs/tags/$Version 2>&1
        git tag -a $Version -m "Release $Version"
    }
    else {
        Write-ColorOutput "Aborted." "Red"
        exit 1
    }
}

Write-ColorOutput "Pushing tag to origin..." "Yellow"
git push origin $Version
if ($LASTEXITCODE -ne 0) {
    Write-ColorOutput "ERROR: Failed to push tag" "Red"
    exit 1
}
Write-ColorOutput "  ✓ Tag pushed successfully" "Green"

Write-Host ""

# ============================================
# Create GitHub Release
# ============================================
Write-ColorOutput "Creating GitHub Release..." "Yellow"

# Generate release notes from recent commits
$releaseNotes = @"
## Oracle MCP Server $Version

### What's New
See commit history for detailed changes.

### Installation
1. Download ``mcp_oracle.exe`` from the assets below
2. Configure your MCP client with the path to the executable
3. Set the required environment variables (ORACLE_USER, ORACLE_PASSWORD, ORACLE_CONNECT_STRING)

### Security Note
This server is **strictly READ-ONLY**. It cannot modify any data or schema in your Oracle database.
"@

$ghArgs = @(
    "release", "create", $Version,
    "mcp_oracle.exe",
    "--title", "Oracle MCP Server $Version",
    "--notes", $releaseNotes
)

if ($Draft) {
    $ghArgs += "--draft"
    Write-ColorOutput "  (Creating as DRAFT release)" "Yellow"
}

& gh @ghArgs

if ($LASTEXITCODE -ne 0) {
    Write-ColorOutput "ERROR: Failed to create GitHub release" "Red"
    exit 1
}

Write-Host ""
Write-ColorOutput "============================================" "Green"
Write-ColorOutput "  RELEASE SUCCESSFUL!" "Green"
Write-ColorOutput "============================================" "Green"
Write-ColorOutput "  Version: $Version" "Green"
Write-ColorOutput "  View at: https://github.com/omandotkom/oraclemcp/releases/tag/$Version" "Green"
Write-ColorOutput "============================================" "Green"
Write-Host ""
