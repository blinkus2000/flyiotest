# Show Fly state plus the app's own live counters.
param([string]$App = "flyiotest-tap")

fly status --app $App
Write-Host ""
try {
    $stats = Invoke-RestMethod -Uri "https://$App.fly.dev/stats" -TimeoutSec 15
    Write-Host "--- /stats (since last machine start) ---"
    $stats | ConvertTo-Json
} catch {
    Write-Host "/stats unreachable - app is probably stopped (auto-stop) or not deployed."
}
