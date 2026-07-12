# flyiotest — Fly.io cost mock for the Animation Platform gateway

A throwaway Go service + load generator to answer one question before we commit real
infrastructure: **what compute and egress does the Go gateway on Fly.io actually use at
~100k active users, with Neon behind it?**

It deploys to a Fly free-trial account, mimics the gateway's *cost profile* (JSON catalog
reads with realistic payload sizes, an authenticated write that does a real ES256 signature
verify like a Supabase JWT check, and a simulated Neon round-trip per query), and you drive
it from your PC with a load generator so the traffic crosses Fly's edge as **real, billable
egress**. No database, no vendors, nothing shared with the real repos.

Not mocked (by design): media. In the real architecture video/images go Cloudflare
Stream/R2 direct to the browser and **never transit the Go service**, so they don't belong
in this measurement.

## The traffic model (100k active users)

Assumptions — tweak the numbers in `scripts/load.ps1` if yours differ:

| Assumption | Value |
|---|---|
| Monthly active users | 100,000 |
| Daily actives (20%) | 20,000 |
| API requests per daily user | ~30 (catalog pages, detail views, an occasional offer) |
| Total API requests | ~600k/day = **~7 rps average, ~35 rps peak** |
| Request mix | 70% `GET /v1/projects` (~20 KB), 25% `GET /v1/projects/{id}` (~3 KB), 5% `POST /v1/offers` (~0.3 KB) |
| Cloudflare edge-cache hit on public GETs | ~85% (they are `public, s-maxage=60`) |

What that predicts for the **Fly origin** (the load test verifies this):

- **Uncached worst case:** ~600k req/day x ~15 KB avg = ~8–9 GB/day = **~250 GB/30d** egress.
- **With the edge cache at 85%:** origin sees only ~115k req/day (~1.3 rps) and
  **~40 GB/30d** egress. This is the realistic production number.
- **Compute:** at 1–35 rps of JSON + one ECDSA verify per write, a single
  `shared-cpu-1x / 256 MB` machine should barely register. The test confirms whether that
  smallest (cheapest) VM size holds at peak.

Note the responses are uncompressed JSON — a worst case. Gzip would cut the JSON egress
roughly 5–8x if we enable it on the real gateway.

## Setup (one time)

1. **Push this repo to GitHub** (private is fine):

   ```
   git remote add origin https://github.com/<you>/flyiotest.git
   git push -u origin main
   ```

2. **Connect Fly to GitHub** — either way works:
   - **Fly dashboard (easiest):** fly.io -> Launch an app -> "Launch from GitHub" -> pick
     `flyiotest`. Fly reads `fly.toml` + `Dockerfile` and sets up deploy-on-push itself.
   - **GitHub Actions (included):** create a token with `fly tokens create deploy`, add it
     as the repo secret `FLY_API_TOKEN` (repo -> Settings -> Secrets -> Actions). Every push
     to `main` then deploys via `.github/workflows/fly-deploy.yml`.

3. **Local CLI (optional but handy for the scripts):**

   ```
   iwr https://fly.io/install.ps1 -useb | iex
   fly auth login
   ```

App names are global on Fly. If `flyiotest-tap` is taken, change `app` in `fly.toml`
(the scripts all accept `-App <name>`).

## Run a measurement

```
scripts\up.ps1                          # create + deploy (or just push to main)
scripts\load.ps1 -Profile average       # 7 rps, 85% edge cache, 15 min - a normal day
scripts\load.ps1 -Profile peak          # 35 rps, 85% edge cache - busiest hour
scripts\load.ps1 -Profile worst         # 35 rps, 0% cache - upper bound, no Cloudflare
scripts\status.ps1                      # fly status + the app's live /stats counters
scripts\down.ps1                        # scale to 0 (keeps the app, costs ~nothing)
scripts\down.ps1 -Destroy               # remove the app entirely
```

The loadgen prints origin rps, KB/request, latency percentiles, and an extrapolated
GB/day and GB/30d. The app's `/stats` endpoint reports the same from the server side.

**Fly's numbers are authoritative.** After a run check:
- Dashboard -> your org -> **Usage/Billing** (egress GB, machine seconds against the trial credit)
- **fly-metrics.net** (Grafana, auto-provisioned) -> `fly_instance_net_sent_bytes` for
  egress over time and CPU utilization for the compute question.

Longer runs (an hour or more at `average`) give more trustworthy extrapolations than
short bursts. The app auto-stops when idle and auto-starts on the first request, so an
idle deployment barely touches the trial credit.

## What this tells us

Multiply the measured GB/30d by Fly's per-GB egress price (North America ~$0.02/GB at
time of writing) and add the machine cost (a shared-cpu-1x is a few dollars/month) to get
the projected gateway bill at 100k users. Remember the real deployment also has Cloudflare
in front doing the edge caching this loadgen only simulates — the `average`/`peak`
profiles are the realistic scenarios, `worst` is the no-CDN ceiling.
