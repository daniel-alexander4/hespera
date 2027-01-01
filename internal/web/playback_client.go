package web

import (
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"hespera/internal/playback"
)

// sessionProfile resolves the client profile a playback session plans for, and
// the client hint its stream URLs must carry (empty when the request named no
// known profile). The stream handlers re-derive the profile per request from
// ?client= + User-Agent (streamRequestProfile), so a client whose UA matches no
// browser — a set-top box that told the session ?client=<key> — would otherwise
// get web-chrome's plan on the stream. Browsers send no hint, so their URLs stay
// byte-identical.
//
// The no-match fallback is logged here, once per session request, rather than
// per stream or segment request. Debug, not Warn: the UA is client-supplied.
func sessionProfile(r *http.Request, hint, handler string) (playback.ClientProfile, string) {
	profile, matched := playback.Profile(hint, r.UserAgent())
	if !matched {
		slog.Debug("playback session: no client profile matched, planning as the default",
			"handler", handler, "profile", profile.Name, "client", hint, "ua", r.UserAgent())
	}
	key, _ := playback.ClientKey(hint)
	return profile, key
}

// withClientHint appends client=<key> to a session-emitted stream URL. A no-op
// for an empty key, so a hint-less session's URL is unchanged.
func withClientHint(u, key string) string {
	if key == "" {
		return u
	}
	sep := "?"
	if strings.Contains(u, "?") {
		sep = "&"
	}
	return u + sep + "client=" + url.QueryEscape(key)
}

// hlsHeight is the tallest picture a conversion is made at for this request's
// client. The playlist and the segments must both use it: it is part of the
// segments' cache key.
func hlsHeight(r *http.Request) int {
	if n := streamRequestProfile(r).HLSMaxHeight; n > 0 {
		return n
	}
	return hlsMaxHeight
}

// segmentsForClient puts the client onto each segment address of a playlist made
// at the client's own height, or the segments would be made at the server's. Any
// other client's playlist is unchanged.
func segmentsForClient(playlist string, r *http.Request) string {
	key, ok := playback.ClientKey(r.URL.Query().Get("client"))
	if !ok || hlsHeight(r) == hlsMaxHeight {
		return playlist
	}
	return strings.ReplaceAll(playlist, ".ts?", ".ts?client="+url.QueryEscape(key)+"&")
}

// streamRequestProfile is the profile a stream request plans for: the ?client=
// hint the session put on its URL, else the request's User-Agent. Used by
// remuxAudioPlan and hlsHeight (burn-in makes no profile-dependent decision).
func streamRequestProfile(r *http.Request) playback.ClientProfile {
	profile, _ := playback.Profile(r.URL.Query().Get("client"), r.UserAgent())
	return profile
}
