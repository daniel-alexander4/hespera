package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"hespera/internal/opensubtitles"
)

// fakeOS is OpenSubtitles: login answers from loginErr, a download from
// download (sess nil = no account).
type fakeOS struct {
	logins    []string
	loginErr  error
	downloads []string
	download  func(sess *opensubtitles.Session) error
}

func (f *fakeOS) Login(_ context.Context, u, p string) (*opensubtitles.Session, error) {
	f.logins = append(f.logins, u+"/"+p)
	if f.loginErr != nil {
		return nil, f.loginErr
	}
	return &opensubtitles.Session{Token: u + "-token", AllowedDownloads: 20}, nil
}

func (f *fakeOS) Download(_ context.Context, _ int64, sess *opensubtitles.Session) (string, string, error) {
	who := "anonymous"
	if sess != nil {
		who = sess.Token
	}
	f.downloads = append(f.downloads, who)
	if f.download != nil {
		if err := f.download(sess); err != nil {
			return "", "", err
		}
	}
	return "link", "a.srt", nil
}

func osTestHandler(t *testing.T) (*Handler, *fakeOS, *time.Time) {
	t.Helper()
	h, _ := newTestHandler(t)
	f := &fakeOS{}
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	h.osAPI, h.clock = f, func() time.Time { return now }
	return h, f, &now
}

func TestOSDownloadUsesOneLogin(t *testing.T) {
	h, f, now := osTestHandler(t)
	ctx := context.Background()
	creds := osCreds{"key", "dan", "pw"}
	get := func(c osCreds) bool {
		t.Helper()
		link, _, signedIn, err := h.osDownload(ctx, f, c, 1)
		if err != nil || link != "link" {
			t.Fatalf("download: %q %v", link, err)
		}
		return signedIn
	}

	// No account, or half of one: nothing is sent but the download.
	for _, c := range []osCreds{{"key", "", ""}, {"key", "dan", ""}, {"key", "", "pw"}} {
		if get(c) || len(f.logins) != 0 {
			t.Fatalf("%v signed in: %v", c, f.logins)
		}
	}
	if !get(creds) || !get(creds) || len(f.logins) != 1 {
		t.Fatalf("two downloads made logins %v", f.logins)
	}
	*now = now.Add(osTokenLife)
	if !get(creds) || len(f.logins) != 2 {
		t.Fatalf("an old token was reused: %v", f.logins)
	}
	creds.password = "new"
	if !get(creds) || len(f.logins) != 3 || f.logins[2] != "dan/new" {
		t.Fatalf("a changed password was not used: %v", f.logins)
	}
}

// OpenSubtitles asks that refused credentials never be sent again.
func TestOSRefusedLoginIsNotRepeated(t *testing.T) {
	h, f, now := osTestHandler(t)
	ctx := context.Background()
	creds := osCreds{"key", "dan", "wrong"}
	f.loginErr = &opensubtitles.StatusError{Op: "login", Code: 401}
	for range 3 {
		if _, _, signedIn, err := h.osDownload(ctx, f, creds, 1); err != nil || signedIn {
			t.Fatalf("a refused login must not stop the download: %v %v", signedIn, err)
		}
		*now = now.Add(48 * time.Hour)
	}
	if len(f.logins) != 1 {
		t.Fatalf("refused credentials sent %d times", len(f.logins))
	}

	// Any other failure is asked again, but not at once.
	creds.password = "right"
	f.loginErr = errors.New("no route")
	for range 2 {
		_, _, _, _ = h.osDownload(ctx, f, creds, 1)
	}
	if len(f.logins) != 2 {
		t.Fatalf("logins after a network failure: %v", f.logins)
	}
	*now = now.Add(osLoginRetry)
	f.loginErr = nil
	if _, _, signedIn, _ := h.osDownload(ctx, f, creds, 1); !signedIn || len(f.logins) != 3 {
		t.Fatalf("no new login after the wait: %v", f.logins)
	}

	// A viewer who left says nothing about OpenSubtitles.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	creds.password = "third"
	f.loginErr = context.Canceled
	_, _, _, _ = h.osDownload(gone, f, creds, 1)
	f.loginErr = nil
	if _, _, signedIn, _ := h.osDownload(ctx, f, creds, 1); !signedIn {
		t.Fatal("a canceled login blocked the next one")
	}
}

func TestOSDownloadFallsBack(t *testing.T) {
	creds := osCreds{"key", "dan", "pw"}
	refuse := func(code int, times int) func(*opensubtitles.Session) error {
		return func(s *opensubtitles.Session) error {
			if s == nil || times == 0 {
				return nil
			}
			times--
			return &opensubtitles.StatusError{Op: "download", Code: code}
		}
	}
	for _, tc := range []struct {
		name      string
		download  func(*opensubtitles.Session) error
		logins    int
		downloads string
		ok        bool
	}{
		{"expired token: one new login", refuse(401, 1), 2, "dan-token dan-token", true},
		{"token never taken: no account", refuse(401, 9), 2, "dan-token dan-token anonymous", true},
		{"another refusal: no account", refuse(403, 9), 1, "dan-token anonymous", true},
		{"told to slow down: stop", refuse(429, 9), 1, "dan-token", false},
		{"used up: stop", func(*opensubtitles.Session) error { return &opensubtitles.QuotaError{} }, 1, "dan-token", false},
	} {
		h, f, _ := osTestHandler(t)
		f.download = tc.download
		_, _, _, err := h.osDownload(context.Background(), f, creds, 1)
		if (err == nil) != tc.ok || len(f.logins) != tc.logins || strings.Join(f.downloads, " ") != tc.downloads {
			t.Errorf("%s: err %v, logins %d, downloads %q", tc.name, err, len(f.logins), f.downloads)
		}
	}
}

// The viewer is told whose limit is used up, when it ends, and what raises it.
func TestOSQuotaMessage(t *testing.T) {
	fetch := func(h *Handler) string {
		t.Helper()
		rr := postForm(t, h.Router(), "/tv/subtitles/fetch", url.Values{"file_id": {"7"}, "lang": {"en"}})
		if rr.Code != http.StatusTooManyRequests {
			t.Fatalf("code %d: %s", rr.Code, rr.Body)
		}
		return rr.Body.String()
	}
	h, f, now := osTestHandler(t)
	h.cfg.OpenSubtitlesAPIKey = "key"
	f.download = func(*opensubtitles.Session) error {
		return &opensubtitles.QuotaError{ResetAt: now.Add(6*time.Hour + time.Minute)}
	}
	if got := fetch(h); !strings.Contains(got, "for this network. More in about 7 hours. A free OpenSubtitles account") {
		t.Errorf("no account: %s", got)
	}
	h.cfg.OpenSubtitlesUsername, h.cfg.OpenSubtitlesPassword = "dan", "pw"
	if got := fetch(h); !strings.Contains(got, "for this account. More in about 7 hours.") || strings.Contains(got, "free") {
		t.Errorf("account: %s", got)
	}
	h.cfg.OpenSubtitlesPassword = "wrong"
	f.loginErr = &opensubtitles.StatusError{Op: "login", Code: 401}
	if got := fetch(h); !strings.Contains(got, "for this network") || !strings.Contains(got, "accept the login saved") {
		t.Errorf("refused account: %s", got)
	}
}

func TestOSAccountForm(t *testing.T) {
	h, f, _ := osTestHandler(t)
	h.cfg.OpenSubtitlesUsername, h.cfg.OpenSubtitlesPassword = "envuser", "envpw"
	ctx := context.Background()
	save := func(user, pw, want string) {
		t.Helper()
		rr := postForm(t, h.Router(), "/settings", url.Values{"opensubtitles_username": {user}, "opensubtitles_password": {pw}})
		if loc := rr.Header().Get("Location"); loc != "/settings?open=integrations&osaccount="+want {
			t.Fatalf("save %q/%q: Location %q, want %q", user, pw, loc, want)
		}
	}
	// A name saved here never goes with the environment's password.
	save("dan", "", "nopassword&downloads=0")
	if len(f.logins) != 0 {
		t.Fatalf("logged in with %v", f.logins)
	}
	save("dan", "secret99", "ok&downloads=20")
	save("dan2", "", "ok&downloads=20")
	if f.logins[len(f.logins)-1] != "dan2/secret99" {
		t.Fatalf("blank password did not keep the saved one: %v", f.logins)
	}
	// Saving again after a refusal asks again.
	f.loginErr = &opensubtitles.StatusError{Op: "login", Code: 401}
	save("dan2", "", "refused&downloads=0")
	f.loginErr = nil
	save("dan2", "", "ok&downloads=20")

	// Not even the end of a password is shown.
	spec, _ := lookupSetting("opensubtitles_password")
	if e := h.configEntryFor(ctx, spec); e.Value != "••••" || e.Source != "custom" {
		t.Fatalf("password entry: %+v", e)
	}
	save("", "", "removed&downloads=0")
	if c := h.effectiveOpenSubtitlesCreds(ctx); c.username != "envuser" || c.password != "envpw" {
		t.Fatalf("after removal: %+v", c)
	}
}
