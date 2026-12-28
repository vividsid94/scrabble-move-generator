package main

import (
	"crypto/subtle"
	"log"
	"net/http"
	"os"
)

// The expensive calls (simulations, the endgame solver, analysis, Wilma)
// are gated by sign-in in Whiffers. The browser no longer calls them here
// directly: it calls whiffers-api's /engine/<call>, which checks the gate
// and relays the request with the X-Internal-Key header. With the
// INTERNAL_API_KEY variable set (same value on both Railway services), these
// paths refuse any request without that key; unset, they stay open (local
// testing, and the window while the browser and whiffers-api switch over).
var internalOnlyPaths = map[string]bool{
	"/bulk-move-gen":         true,
	"/solve-endgame":         true,
	"/solve-endgame-exact":   true,
	"/solve-endgame-explain": true,
	"/endgame-run":           true,
	"/simulate-series":       true,
	"/champ-moves":           true,
	"/coach-grade":           true,
	"/winny-move":            true,
	"/mini-bot-turn":         true,
	"/defense-sim":           true,
	"/game-top-moves":        true,
}

func requireInternalKey(next http.Handler) http.Handler {
	key := os.Getenv("INTERNAL_API_KEY")
	if key == "" {
		log.Println("INTERNAL_API_KEY not set: gated endpoints are open")
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if internalOnlyPaths[r.URL.Path] && r.Method != http.MethodOptions {
			got := r.Header.Get("X-Internal-Key")
			if subtle.ConstantTimeCompare([]byte(got), []byte(key)) != 1 {
				setCORSHeaders(w, r)
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
