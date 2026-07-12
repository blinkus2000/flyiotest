# Create (if needed) and deploy the load-mock app. Requires flyctl and `fly auth login`.
param([string]$App = "flyiotest-tap")

fly status --app $App *> $null
if (-not $?) {
    Write-Host "App '$App' not found on Fly - creating it..."
    fly apps create $App
    if (-not $?) {
        Write-Host "Create failed. The name may be taken globally; edit fly.toml and pass -App."
        exit 1
    }
}
fly deploy --app $App
if ($?) {
    Write-Host ""
    Write-Host "Up. Base URL: https://$App.fly.dev  (stats: https://$App.fly.dev/stats)"
}
