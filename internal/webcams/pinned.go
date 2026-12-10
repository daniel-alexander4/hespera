package webcams

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// pinnedHTTP is a client that follows redirects only to https on host: every
// source after the Park Service talks to one host, and an answer that sends
// it anywhere else is refused.
func pinnedHTTP(host string) *http.Client {
	return &http.Client{Timeout: apiTimeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || req.URL.Hostname() != host {
			return fmt.Errorf("refusing redirect off %s to %s", via[0].URL.Host, req.URL.Redacted())
		}
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return nil
	}}
}

// pinnedPicture is raw when it is a picture on host over https (and passes
// ImageURL), "" otherwise: a list is the only source of these addresses, and
// the household's browsers are pointed at nothing off the source's own host.
func pinnedPicture(raw, host string) string {
	u := ImageURL(strings.TrimSpace(raw))
	if u == "" {
		return ""
	}
	p, err := url.Parse(u)
	if err != nil || p.Scheme != "https" || p.Hostname() != host || p.Port() != "" {
		return ""
	}
	return u
}
