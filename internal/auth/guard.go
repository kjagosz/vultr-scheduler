package auth

import (
	"log"
	"net/http"
	"time"
)

// Guard returns a middleware that enforces optional auth based on either UI token or Basic Auth.
// If both are empty, the middleware is a no-op.
func Guard(basicUser, basicPass, uiToken string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			defer func() {
				log.Printf("[INFO] access %s %s -> %d in %dms",
					r.Method, r.URL.Path, statusFromWriter(w), time.Since(start).Milliseconds())
			}()

			if uiToken == "" && basicUser == "" {
				next.ServeHTTP(w, r)
				return
			}

			// Token
			if uiToken != "" {
				if r.Header.Get("X-UI-Token") == uiToken || r.URL.Query().Get("token") == uiToken {
					next.ServeHTTP(w, r)
					return
				}
			}
			// Basic
			if basicUser != "" {
				u, p, ok := r.BasicAuth()
				if ok && u == basicUser && p == basicPass {
					next.ServeHTTP(w, r)
					return
				}
			}
			log.Printf("[WARN] unauthorized request %s %s from %s", r.Method, r.URL.Path, r.RemoteAddr)
			w.Header().Set("WWW-Authenticate", "Basic realm=Restricted")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		})
	}
}

// statusFromWriter returns 200 by default as http.ResponseWriter doesn't expose status code.
func statusFromWriter(w http.ResponseWriter) int { return 200 }
