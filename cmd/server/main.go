// flyiotest server: a stand-in for the Animation Platform Go gateway, used only to
// measure Fly.io compute and egress under a realistic traffic shape.
//
// It mimics the gateway's cost profile, not its logic:
//   - GET /v1/projects        catalog page (~24 items, ~20 KB JSON), simulated Neon read
//   - GET /v1/projects/{id}   project detail (~3 KB JSON), simulated Neon read
//   - POST /v1/offers         authenticated write: one real ES256 signature verify
//     (the same crypto a Supabase JWT check costs) + simulated Neon write
//   - GET /stats              live counters: requests, bytes out, projected GB/30d
//   - GET /healthz
//
// No database, no vendors. DB latency is a sleep (DB_LATENCY_MS, default 6ms +/- 50%).
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	mrand "math/rand"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type Project struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Thumbnail   string    `json:"thumbnail"`
	PriceCents  int       `json:"price_cents"`
	Currency    string    `json:"currency"`
	Tags        []string  `json:"tags"`
	CreatorID   string    `json:"creator_id"`
	CreatorName string    `json:"creator_name"`
	DurationSec int       `json:"duration_sec"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

const (
	catalogSize = 500
	pageSize    = 24
)

var (
	projects []Project

	startedAt  = time.Now()
	totalReqs  atomic.Int64
	totalBytes atomic.Int64

	dbLatency time.Duration

	// A real ES256 verify per authenticated request, so CPU cost matches what
	// validating a Supabase JWT via JWKS costs the real gateway.
	jwtPub    *ecdsa.PublicKey
	jwtDigest [32]byte
	jwtSig    []byte
)

func main() {
	ms := 6
	if v := os.Getenv("DB_LATENCY_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			ms = n
		}
	}
	dbLatency = time.Duration(ms) * time.Millisecond

	priv, err := ecdsa.GenerateKey(elliptic.P256(), crand.Reader)
	if err != nil {
		log.Fatal(err)
	}
	jwtPub = &priv.PublicKey
	jwtDigest = sha256.Sum256([]byte(`{"sub":"mock-user","role":"creator","exp":9999999999}`))
	jwtSig, err = ecdsa.SignASN1(crand.Reader, priv, jwtDigest[:])
	if err != nil {
		log.Fatal(err)
	}

	projects = generateProjects(catalogSize)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /stats", handleStats)
	mux.HandleFunc("GET /v1/projects", handleList)
	mux.HandleFunc("GET /v1/projects/{id}", handleDetail)
	mux.HandleFunc("POST /v1/offers", handleOffer)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "flyiotest: Animation Platform gateway load mock. See /stats.")
	})

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	log.Printf("flyiotest server listening on :%s (simulated DB latency %v)", port, dbLatency)
	log.Fatal(http.ListenAndServe(":"+port, count(mux)))
}

// count wraps the mux to track request count and response bytes for /stats.
func count(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		totalReqs.Add(1)
		next.ServeHTTP(&countingWriter{ResponseWriter: w}, r)
	})
}

type countingWriter struct{ http.ResponseWriter }

func (w *countingWriter) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	totalBytes.Add(int64(n))
	return n, err
}

func simulateNeon() {
	if dbLatency <= 0 {
		return
	}
	// +/- 50% jitter around the configured round-trip.
	jitter := time.Duration(mrand.Int63n(int64(dbLatency))) - dbLatency/2
	time.Sleep(dbLatency + jitter)
}

func verifyJWT() bool {
	return ecdsa.VerifyASN1(jwtPub, jwtDigest[:], jwtSig)
}

func handleList(w http.ResponseWriter, r *http.Request) {
	page := 0
	if p, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && p > 0 {
		page = p - 1
	}
	start := (page * pageSize) % catalogSize
	end := min(start+pageSize, catalogSize)
	simulateNeon()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, s-maxage=60, stale-while-revalidate=300")
	json.NewEncoder(w).Encode(map[string]any{
		"projects": projects[start:end],
		"page":     page + 1,
		"total":    catalogSize,
	})
}

func handleDetail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	idx := 0
	if n, err := strconv.Atoi(strings.TrimPrefix(id, "prj_")); err == nil {
		idx = n % catalogSize
	}
	simulateNeon()
	p := projects[idx]
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, s-maxage=60, stale-while-revalidate=300")
	json.NewEncoder(w).Encode(map[string]any{
		"project":          p,
		"long_description": longDescription(idx),
	})
}

func handleOffer(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") == "" {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprintln(w, `{"error":"missing bearer token"}`)
		return
	}
	if !verifyJWT() {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	simulateNeon() // read: load project + ownership check
	simulateNeon() // write: insert offer
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]any{
		"id":         fmt.Sprintf("off_%d", mrand.Int63()),
		"status":     "pending",
		"created_at": time.Now().UTC(),
	})
}

func handleStats(w http.ResponseWriter, r *http.Request) {
	up := time.Since(startedAt).Seconds()
	reqs := totalReqs.Load()
	bytes := totalBytes.Load()
	avg := 0.0
	if reqs > 0 {
		avg = float64(bytes) / float64(reqs)
	}
	gbPerDay := float64(bytes) / up * 86400 / 1e9
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]any{
		"uptime_seconds":       int64(up),
		"requests":             reqs,
		"bytes_out":            bytes,
		"avg_bytes_per_req":    int64(avg),
		"avg_rps":              float64(reqs) / up,
		"projected_gb_per_day": gbPerDay,
		"projected_gb_per_30d": gbPerDay * 30,
	})
}

// --- deterministic fake catalog -------------------------------------------

var tagPool = []string{"2d", "3d", "stop-motion", "anime", "pilot", "short", "series", "comedy", "drama", "kids", "scifi", "fantasy"}

func generateProjects(n int) []Project {
	r := mrand.New(mrand.NewSource(42))
	out := make([]Project, n)
	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range out {
		tags := make([]string, 3)
		for j := range tags {
			tags[j] = tagPool[r.Intn(len(tagPool))]
		}
		created := base.Add(time.Duration(r.Intn(500*24)) * time.Hour)
		out[i] = Project{
			ID:          fmt.Sprintf("prj_%d", i),
			Title:       fmt.Sprintf("Animated Project %d: %s %s", i, titleWord(tags[0]), titleWord(tags[1])),
			Description: loremChunk(r, 200),
			Thumbnail:   fmt.Sprintf("https://imagedelivery.example/thumb/prj_%d/public", i),
			PriceCents:  (r.Intn(200) + 10) * 1000,
			Currency:    "USD",
			Tags:        tags,
			CreatorID:   fmt.Sprintf("usr_%d", r.Intn(2000)),
			CreatorName: fmt.Sprintf("Studio %c%c Animation", 'A'+r.Intn(26), 'a'+r.Intn(26)),
			DurationSec: r.Intn(1400) + 60,
			CreatedAt:   created,
			UpdatedAt:   created.Add(time.Duration(r.Intn(90*24)) * time.Hour),
		}
	}
	return out
}

func longDescription(idx int) string {
	r := mrand.New(mrand.NewSource(int64(idx)))
	return loremChunk(r, 2000)
}

func titleWord(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

var words = strings.Fields("animation platform creator marketplace pilot episode storyboard render frame character rig scene cut color sound score pitch deal offer license stream master delivery festival audience")

func loremChunk(r *mrand.Rand, approxLen int) string {
	var b strings.Builder
	for b.Len() < approxLen {
		b.WriteString(words[r.Intn(len(words))])
		b.WriteByte(' ')
	}
	return strings.TrimSpace(b.String())
}
