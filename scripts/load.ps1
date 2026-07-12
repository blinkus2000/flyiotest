# Run the load generator locally against the deployed app.
# Presets model ~100k monthly active users (see README for the math):
#   -Profile average : 7 rps, 85% edge-cache hit (a normal day; Cloudflare absorbs most GETs)
#   -Profile peak    : 35 rps, 85% edge-cache hit (busiest hour)
#   -Profile worst   : 35 rps, 0% cache (every request hits Fly - upper bound)
param(
    [string]$App = "flyiotest-tap",
    [ValidateSet("average", "peak", "worst")]
    [string]$Profile = "average",
    [string]$Duration = "15m"
)

$rps = 7; $cache = 0.85
if ($Profile -eq "peak")  { $rps = 35; $cache = 0.85 }
if ($Profile -eq "worst") { $rps = 35; $cache = 0 }

Push-Location (Split-Path $PSScriptRoot -Parent)
go run ./cmd/loadgen -url "https://$App.fly.dev" -rps $rps -cache-hit $cache -duration $Duration
Pop-Location
