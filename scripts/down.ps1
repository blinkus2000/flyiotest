# Take the mock down. Default: scale to 0 machines (app kept, costs ~nothing).
# -Destroy removes the app entirely.
param(
    [string]$App = "flyiotest-tap",
    [switch]$Destroy
)

if ($Destroy) {
    fly apps destroy $App --yes
} else {
    fly scale count 0 --app $App --yes
    Write-Host "Scaled to 0. Bring it back with scripts\up.ps1 (or: fly scale count 1 --app $App)."
}
