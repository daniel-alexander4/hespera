package web

import (
	"log/slog"
	"net"
	"net/http"
	"strings"

	"hespera/internal/config"
)

// localSuffixes are name suffixes public DNS never answers for, so a page on
// the open web cannot make a browser send one of them as its own Host.
var localSuffixes = []string{".local", ".lan", ".home.arpa", ".internal", ".localhost"}

// hostAllowed reports whether a request's Host names this server rather than
// a DNS name an attacker controls. It is the DNS-rebinding defence: a page on
// evil.example can re-point its own name at 127.0.0.1 or this box's LAN
// address, and its requests then arrive with Origin == Host == evil.example —
// csrfGuard's same-origin check passes and isLoopbackRequest is true, because
// the TCP peer really is local. The browser always sends the attacker's name
// as Host, so refusing names that could be the attacker's closes the attack.
//
// Allowed with no configuration: an empty Host (HTTP/1.0, never a browser),
// IP literals (rebinding needs a name), single-label names (`localhost`,
// `plex`, `hespera` — resolved by the machine or the LAN's own DNS; every IPv6
// literal, zone and all, is dotless and lands here too), *.localhost,
// and names under the local-only suffixes. Anything else must be listed in
// extra (HESPERA_ALLOWED_HOSTS, plus the HESPERA_LISTEN host).
func hostAllowed(rawHost string, extra []string) bool {
	h := config.NormalizeHost(rawHost)
	if h == "" || net.ParseIP(h) != nil || !strings.Contains(h, ".") {
		return true
	}
	for _, s := range localSuffixes {
		if strings.HasSuffix(h, s) {
			return true
		}
	}
	for _, e := range extra {
		if h == e {
			return true
		}
	}
	return false
}

// hostGuard refuses, with 421 Misdirected Request, any request whose Host is
// not hostAllowed. The refusal is logged at Debug only: a hostile page must
// not be able to drive a log write per request. The body names the host and
// the setting, which is what a legitimately refused operator needs.
func hostGuard(extra []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostAllowed(r.Host, extra) {
			slog.Debug("host refused", "host", r.Host, "path", r.URL.Path)
			http.Error(w, "Hespera does not answer to the host name "+config.NormalizeHost(r.Host)+
				" — add it to HESPERA_ALLOWED_HOSTS if it is yours", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// HTTPHandler is what the HTTP server serves: Router() behind hostGuard. Serve
// this, never Router() directly — Router() alone has no DNS-rebinding defence
// (it stays unguarded so handler tests can use httptest's default Host).
func (h *Handler) HTTPHandler() http.Handler {
	extra := append([]string(nil), h.cfg.AllowedHosts...)
	if listen := config.NormalizeHost(h.cfg.Listen); listen != "" {
		extra = append(extra, listen)
	}
	return hostGuard(extra, h.Router())
}
