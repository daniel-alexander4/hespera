package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"sync"
	"time"

	"hespera/internal/opensubtitles"
)

const (
	// osTokenLife is how long a login is reused. OpenSubtitles' tokens last a
	// day; one refused earlier is replaced when a download is answered 401.
	osTokenLife = 23 * time.Hour
	// osLoginRetry is the wait after a login that failed for a reason other than
	// the credentials. OpenSubtitles allows 30 logins an hour.
	osLoginRetry = 5 * time.Minute
)

// osDownloader is the part of opensubtitles.OSClient a download needs.
type osDownloader interface {
	Login(ctx context.Context, username, password string) (*opensubtitles.Session, error)
	Download(ctx context.Context, fileID int64, sess *opensubtitles.Session) (link, fileName string, err error)
}

// osCreds is the saved OpenSubtitles account, with the consumer key the token
// it yields belongs to.
type osCreds struct{ key, username, password string }

func (c osCreds) complete() bool { return c.username != "" && c.password != "" }

// osAuth keeps one OpenSubtitles login in memory. The mutex is held through a
// login, so two downloads at once sign in once. A restart signs in again.
type osAuth struct {
	mu      sync.Mutex
	creds   osCreds
	sess    *opensubtitles.Session
	expires time.Time
	// refused: OpenSubtitles answered 401 to creds. They are not sent again
	// until they change, or are saved again in Settings.
	refused bool
	retryAt time.Time
}

// session returns a signed-in session for creds, or nil to download with no
// account: none saved, refused, or OpenSubtitles couldn't be asked just now.
func (a *osAuth) session(ctx context.Context, api osDownloader, creds osCreds, now time.Time) *opensubtitles.Session {
	if !creds.complete() {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.creds != creds {
		a.reset(creds)
	}
	if a.sess != nil && now.Before(a.expires) {
		return a.sess
	}
	a.sess = nil
	if a.refused || now.Before(a.retryAt) {
		return nil
	}
	sess, err := api.Login(ctx, creds.username, creds.password)
	if err != nil {
		var se *opensubtitles.StatusError
		switch {
		case errors.As(err, &se) && se.Code == http.StatusUnauthorized:
			a.refused = true
		case ctx.Err() != nil:
			return nil // the viewer left; that says nothing about OpenSubtitles
		default:
			a.retryAt = now.Add(osLoginRetry)
		}
		slog.Warn("opensubtitles login failed; downloading without an account", "refused", a.refused, "err", err)
		return nil
	}
	a.sess, a.expires = sess, now.Add(osTokenLife)
	return sess
}

// now is Handler.clock, which tests pin, or the real time.
func (h *Handler) now() time.Time {
	if h.clock != nil {
		return h.clock()
	}
	return time.Now()
}

func (a *osAuth) reset(creds osCreds) {
	a.creds, a.sess, a.expires, a.refused, a.retryAt = creds, nil, time.Time{}, false, time.Time{}
}

// forget drops sess if it is still the one held: a download was answered 401.
func (a *osAuth) forget(sess *opensubtitles.Session) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sess == sess {
		a.sess = nil
	}
}

// retry lets creds be tried afresh: the user just saved them.
func (a *osAuth) retry(creds osCreds) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reset(creds)
}

func (a *osAuth) wasRefused(creds osCreds) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.creds == creds && a.refused
}

// osDownload asks for a subtitle's link with the saved account, if there is
// one. An account that can't be used never stops a download: it goes on without
// one. A used-up account does, because the limit is the account's.
// signedIn reports whether the answer was given to the account.
func (h *Handler) osDownload(ctx context.Context, api osDownloader, creds osCreds, fileID int64) (link, fileName string, signedIn bool, err error) {
	for try := 0; try < 2; try++ {
		sess := h.osAuth.session(ctx, api, creds, h.now())
		if sess == nil {
			break
		}
		link, fileName, err = api.Download(ctx, fileID, sess)
		var se *opensubtitles.StatusError
		if !errors.As(err, &se) || se.Code == http.StatusTooManyRequests {
			return link, fileName, true, err
		}
		slog.Warn("opensubtitles refused a signed-in download", "status", se.Code)
		if se.Code != http.StatusUnauthorized {
			break
		}
		h.osAuth.forget(sess) // an expired token: sign in once more
	}
	link, fileName, err = api.Download(ctx, fileID, nil)
	return link, fileName, false, err
}

// osQuotaMessage tells the viewer the day's downloads are used up, whose limit
// it was, and what would raise it.
func (h *Handler) osQuotaMessage(q *opensubtitles.QuotaError, creds osCreds, signedIn bool) string {
	msg := "OpenSubtitles\u2019 daily download limit is used up"
	if signedIn {
		msg += " for this account."
	} else {
		msg += " for this network."
	}
	if left := q.ResetAt.Sub(h.now()); left > 0 && left <= 48*time.Hour {
		if hours := int(math.Ceil(left.Hours())); hours > 1 {
			msg += fmt.Sprintf(" More in about %d hours.", hours)
		} else {
			msg += " More within the hour."
		}
	}
	switch {
	case signedIn:
	case h.osAuth.wasRefused(creds):
		msg += " OpenSubtitles didn\u2019t accept the login saved in Settings."
	case !creds.complete():
		msg += " A free OpenSubtitles account, added in Settings, raises it."
	}
	return msg
}

// effectiveOpenSubtitlesCreds resolves the account: a name saved in Settings
// goes with the password saved there, never with the environment's; without one
// the environment's name is used, with either password.
func (h *Handler) effectiveOpenSubtitlesCreds(ctx context.Context) osCreds {
	c := osCreds{
		key:      h.effectiveOpenSubtitlesKey(ctx),
		username: h.appSetting(ctx, "opensubtitles_username"),
		password: h.appSetting(ctx, "opensubtitles_password"),
	}
	if c.username == "" {
		c.username = h.cfg.OpenSubtitlesUsername
		if c.password == "" {
			c.password = h.cfg.OpenSubtitlesPassword
		}
	}
	return c
}

// saveOpenSubtitlesAccount stores the account and tries it once, so a mistyped
// password is said on the page rather than found at the next download. A blank
// name removes both; a blank password keeps the saved one. The answer is the
// settings page's osaccount value.
func (h *Handler) saveOpenSubtitlesAccount(ctx context.Context, username, password string) (outcome string, downloads int, err error) {
	if err := h.saveAPIKey(ctx, "opensubtitles_username", username); err != nil {
		return "", 0, err
	}
	if username == "" || password != "" {
		if username == "" {
			password = ""
		}
		if err := h.saveAPIKey(ctx, "opensubtitles_password", password); err != nil {
			return "", 0, err
		}
	}
	if username == "" {
		return "removed", 0, nil
	}
	creds := h.effectiveOpenSubtitlesCreds(ctx)
	api := h.osClient(ctx)
	if !creds.complete() {
		return "nopassword", 0, nil
	}
	if api == nil {
		return "unchecked", 0, nil
	}
	h.osAuth.retry(creds)
	if sess := h.osAuth.session(ctx, api, creds, h.now()); sess != nil {
		return "ok", sess.AllowedDownloads, nil
	}
	if h.osAuth.wasRefused(creds) {
		return "refused", 0, nil
	}
	return "unchecked", 0, nil
}

// osClient is the client downloads and logins use, or nil without a key.
func (h *Handler) osClient(ctx context.Context) osDownloader {
	if h.osAPI != nil {
		return h.osAPI
	}
	if c := opensubtitles.New(h.effectiveOpenSubtitlesKey(ctx), h.effectiveOpenSubtitlesUserAgent(ctx)); c != nil {
		return c
	}
	return nil
}
