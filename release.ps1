# Steps to build a release ready file.
[CmdletBinding()]
param(
    [Parameter(HelpMessage="Version string to include, overrides the version from CHANGELOG.")]
    [string] $Version = ""
)

if ($Version -eq "") {
    # It's a little brittle but as long as the changelog format is kept it should work.
    $Version = (Get-Content CHANGELOG.md | select-string '## \[(\d+\.\d+\.\d+)\]')[0].Matches.Groups[1].Value
}

# go-licenses is pinned as a tool in go.mod. `go tool` builds the tool for GOOS/GOARCH, so clear them
# while running it, otherwise cross-compiling (e.g. GOOS=windows on Linux) would build an unrunnable binary.
# The report is the same for every target since there are no OS-specific dependencies.
$targetOS, $targetArch = $env:GOOS, $env:GOARCH
$env:GOOS, $env:GOARCH = $null, $null
try {
    go tool go-licenses report ./cmd/tapatcher/ ./lib/patcher/ --template ./misc/license.tmpl > cmd/tapatcher/files/LICENSES.md
    if ($LASTEXITCODE -ne 0) {
        throw "go-licenses failed"
    }
} finally {
    $env:GOOS, $env:GOARCH = $targetOS, $targetArch
}

go build -ldflags "-X main.Version=$Version" ./cmd/tapatcher
if ($LASTEXITCODE -ne 0) {
    throw "go build failed"
}
