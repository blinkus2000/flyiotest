// loadgen drives the flyiotest server from your local machine so the traffic
// crosses Fly's edge and shows up as real egress + compute on the Fly dashboard.
//
// It models the Animation Platform at ~100k monthly active users:
//   - request mix: 70% catalog list, 25% project detail, 5% offer POST
//   - -cache-hit simulates the Cloudflare edge cache: that fraction of public
//     GETs never reaches the origin (they are counted but not sent), because in
//     production Cloudflare serves them. Set -cache-hit 0 for worst case.
//
// Example (average day, 85% edge cache):
//
//	go run ./cmd/loadgen -url https://<app>.fly.dev -rps 7 -duration 15m
//
// Example (peak hour, no cache = worst case):
//
//	go run ./cmd/loadgen -url https://<app>.fly.dev -rps 35 -cache-hit 0 -duration 10m
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

func main() {
	url := flag.String("url", "http://localhost:8080", "base URL of the flyiotest server")
	rps := flag.Float64("rps", 7, "user-facing requests per second to model")
	duration := flag.Duration("duration", 10*time.Minute, "how long to run")
	cacheHit := flag.Float64("cache-hit", 0.85, "fraction of public GETs absorbed by the simulated Cloudflare edge cache (0..1)")
	flag.Parse()

	var (
		sent, cached, errs atomic.Int64
		bytesIn            atomic.Int64
		mu                 sync.Mutex
		latencies          []time.Duration
	)

	client := &http.Client{Timeout: 30 * time.Second}
	sem := make(chan struct{}, 256)
	var wg sync.WaitGroup
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))

	do := func(method, path string, auth bool, body []byte) {
		defer wg.Done()
		defer func() { <-sem }()
		var rdr io.Reader
		if body != nil {
			rdr = bytes.NewReader(body)
		}
		req, err := http.NewRequest(method, *url+path, rdr)
		if err != nil {
			errs.Add(1)
			return
		}
		if auth {
			req.Header.Set("Authorization", "Bearer mock-token")
			req.Header.Set("Content-Type", "application/json")
		}
		start := time.Now()
		resp, err := client.Do(req)
		if err != nil {
			errs.Add(1)
			return
		}
		n, _ := io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		el := time.Since(start)
		if resp.StatusCode >= 400 {
			errs.Add(1)
			return
		}
		sent.Add(1)
		bytesIn.Add(n)
		mu.Lock()
		latencies = append(latencies, el)
		mu.Unlock()
	}

	fmt.Printf("loadgen: %s at %.1f rps for %v (edge cache-hit %.0f%%)\n", *url, *rps, *duration, *cacheHit*100)
	deadline := time.After(*duration)
	tick := time.NewTicker(time.Duration(float64(time.Second) / *rps))
	defer tick.Stop()
	report := time.NewTicker(10 * time.Second)
	defer report.Stop()
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	started := time.Now()

loop:
	for {
		select {
		case <-deadline:
			break loop
		case <-interrupt:
			fmt.Println("\ninterrupted, summarizing...")
			break loop
		case <-report.C:
			el := time.Since(started).Seconds()
			fmt.Printf("  %5.0fs  origin-reqs=%-7d edge-cached=%-7d errors=%-4d egress=%.1f MB (%.1f KB/req)\n",
				el, sent.Load(), cached.Load(), errs.Load(),
				float64(bytesIn.Load())/1e6, avgKB(bytesIn.Load(), sent.Load()))
		case <-tick.C:
			r := rng.Float64()
			var method, path string
			var auth bool
			var body []byte
			switch {
			case r < 0.70:
				method, path = "GET", fmt.Sprintf("/v1/projects?page=%d", rng.Intn(20)+1)
			case r < 0.95:
				method, path = "GET", fmt.Sprintf("/v1/projects/prj_%d", rng.Intn(500))
			default:
				method, path, auth = "POST", "/v1/offers", true
				body = fmt.Appendf(nil, `{"project_id":"prj_%d","amount_cents":%d}`, rng.Intn(500), (rng.Intn(200)+10)*1000)
			}
			if method == "GET" && rng.Float64() < *cacheHit {
				cached.Add(1) // Cloudflare would serve this; origin never sees it
				continue
			}
			sem <- struct{}{}
			wg.Add(1)
			go do(method, path, auth, body)
		}
	}
	wg.Wait()

	elapsed := time.Since(started).Seconds()
	s, c, e, b := sent.Load(), cached.Load(), errs.Load(), bytesIn.Load()
	fmt.Printf("\n=== summary after %.0fs ===\n", elapsed)
	fmt.Printf("modeled user requests : %d (%.1f rps)\n", s+c+e, float64(s+c+e)/elapsed)
	fmt.Printf("served by edge cache  : %d (never reached Fly)\n", c)
	fmt.Printf("hit the Fly origin    : %d (%.2f rps)   errors: %d\n", s, float64(s)/elapsed, e)
	fmt.Printf("origin egress observed: %.1f MB (%.1f KB/req)\n", float64(b)/1e6, avgKB(b, s))

	mu.Lock()
	if len(latencies) > 0 {
		slices.Sort(latencies)
		p := func(q float64) time.Duration { return latencies[int(q*float64(len(latencies)-1))] }
		fmt.Printf("latency p50/p95/p99   : %v / %v / %v\n",
			p(0.50).Round(time.Millisecond), p(0.95).Round(time.Millisecond), p(0.99).Round(time.Millisecond))
	}
	mu.Unlock()

	perDay := float64(b) / elapsed * 86400 / 1e9
	fmt.Printf("\nextrapolated at this sustained rate:\n")
	fmt.Printf("  origin egress: %.2f GB/day  ->  %.1f GB/30d\n", perDay, perDay*30)
	fmt.Printf("\nFly's own numbers are authoritative: dashboard usage page and\nfly-metrics.net (fly_instance_net_sent_bytes) for this app.\n")
}

func avgKB(b, n int64) float64 {
	if n == 0 {
		return 0
	}
	return float64(b) / float64(n) / 1e3
}
