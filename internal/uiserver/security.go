package uiserver

import (
	"crypto/subtle"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strings"

	"agentum/internal/agentlog"
)

// guard protects the interface from anything that is not the interface itself:
// a foreign Host means the request was rebound to this port from another name,
// a foreign Origin or a cross-site request means another page is calling, and a
// missing session token means the caller never saw the interface URL.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w)
		if !cleanPath(r.URL.Path) {
			writeError(w, http.StatusBadRequest, "некорректный путь запроса")
			return
		}
		if !IsLoopback(r.Host) {
			writeError(w, http.StatusMisdirectedRequest, "сервер доступен только на 127.0.0.1")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !sameOrigin(origin, r.Host) {
			writeError(w, http.StatusForbidden, "чужой Origin отклонён")
			return
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
			writeError(w, http.StatusForbidden, "запрос с чужого сайта отклонён")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") && !s.authorized(r) {
			writeError(w, http.StatusUnauthorized, "нужен токен сессии")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// setSecurityHeaders pins the content type, blocks embedding, and keeps the
// front end to its own files.
func setSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; "+
		"img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
}

// IsLoopback reports whether a Host header names the local machine: the name
// "localhost" with or without a port, or a loopback IP address. Every other
// host is a domain that could have been pointed at this port by DNS.
func IsLoopback(host string) bool {
	name, _, err := net.SplitHostPort(host)
	if err != nil {
		// A Host without a port is still checked.
		name = host
	}
	if strings.EqualFold(strings.TrimSpace(name), "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(name, "[]"))
	return ip != nil && ip.IsLoopback()
}

// sameOrigin reports whether an Origin header belongs to the address the
// request was sent to. An Origin of "null" — a sandboxed page or a file — is
// never accepted.
func sameOrigin(origin, host string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	return strings.EqualFold(u.Host, host)
}

// authorized checks the session token, taken from the header the front end sets
// or from the query parameter the event stream uses.
func (s *Server) authorized(r *http.Request) bool {
	given := r.Header.Get("X-Agentum-Token")
	if given == "" {
		given = r.URL.Query().Get("token")
	}
	if given == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(given), []byte(s.token)) == 1
}

// writeError answers with a JSON error message.
func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// writeJSON answers with a JSON payload.
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// tail returns the last n events, oldest first.
func tail(events []agentlog.Event, n int) []agentlog.Event {
	if len(events) <= n {
		return events
	}
	return events[len(events)-n:]
}
