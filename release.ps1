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

# go-licenses and go-winres are pinned as tools in go.mod. `go tool` builds the tool for GOOS/GOARCH, so clear them
# while running them, otherwise cross-compiling (e.g. GOOS=windows on Linux) would build an unrunnable binary.
# The report is the same for every target since there are no OS-specific dependencies.
$targetOS, $targetArch = $env:GOOS, $env:GOARCH
$env:GOOS, $env:GOARCH = $null, $null
try {
    go tool go-licenses report ./cmd/tapatcher/ ./lib/patcher/ --template ./misc/license.tmpl > cmd/tapatcher/files/LICENSES.md
    if ($LASTEXITCODE -ne 0) {
        throw "go-licenses failed"
    }

    # Windows manifest, version info and icon. go build picks the file up by its name, only for windows/amd64.
    # The manifest makes it run as a normal user. Without one, Windows can demand administrator rights for
    # programs with words such as "patch" in their name (it only does that for 32-bit ones).
    go tool go-winres make --in misc/winres/winres.json --out cmd/tapatcher/rsrc --arch amd64 --product-version $Version --file-version $Version
    if ($LASTEXITCODE -ne 0) {
        throw "go-winres failed"
    }
} finally {
    $env:GOOS, $env:GOARCH = $targetOS, $targetArch
}

go build -ldflags "-X main.Version=$Version" ./cmd/tapatcher
if ($LASTEXITCODE -ne 0) {
    throw "go build failed"
}
