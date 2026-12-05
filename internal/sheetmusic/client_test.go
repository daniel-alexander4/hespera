package sheetmusic

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const workWikitext = `{{#fte:imslppage
| *****AUDIO***** =
{{#fte:imslpaudio
|File Name 1=PMLP1458-recording.mp3
|Copyright=Creative Commons Attribution-NonCommercial-NoDerivs 4.0
}}
| *****FILES***** =
====Complete====
{{#fte:imslpfile
|File Name 1=PMLP1458-Beethoven_sonata.pdf
|File Description 1=Complete Score
|Publisher Information={{P|Johann André||Offenbach|n.d.[1810]|||3062}}
|Copyright=Public Domain
}}
{{#fte:imslpfile
|File Name 1=PMLP1458-part1.pdf
|File Description 1=''Movement I'' ([[Adagio|Adagio sostenuto]])
|File Name 2=PMLP1458-part2.pdf
|File Description 2={{Hidden|x}}Movement II<br>
|Copyright=Non-PD US
}}
{{#fte:imslpfile
|File Name 1=bad|name.pdf
|Copyright=Public Domain
}}
}}`

func TestParseWorkFiles(t *testing.T) {
	files := ParseWorkFiles(workWikitext)
	if len(files) != 3 {
		t.Fatalf("got %d files: %+v", len(files), files)
	}
	if f := files[0]; f.Name != "PMLP1458-Beethoven_sonata.pdf" || f.Copyright != "Public Domain" || f.Edition != "Johann André, Offenbach, n.d.[1810]" {
		t.Fatalf("first file: %+v", f)
	}
	if f := files[1]; f.Description != "Movement I (Adagio sostenuto)" || f.Copyright != "Non-PD US" {
		t.Fatalf("markup should be stripped: %+v", f)
	}
	if f := files[2]; f.Name != "PMLP1458-part2.pdf" || f.Description != "Movement II" {
		t.Fatalf("second file of a block: %+v", f)
	}
	for _, f := range files {
		if strings.HasSuffix(f.Name, ".mp3") {
			t.Fatal("audio listed as a score")
		}
	}
}

func TestSplitWorkTitle(t *testing.T) {
	name, composer := SplitWorkTitle("Cello Suite No.1, BWV 1007 (Bach, Johann Sebastian)")
	if name != "Cello Suite No.1, BWV 1007" || composer != "Johann Sebastian Bach" {
		t.Fatalf("%q / %q", name, composer)
	}
	if name, composer := SplitWorkTitle("Plain"); name != "Plain" || composer != "" {
		t.Fatalf("%q / %q", name, composer)
	}
}

func TestLinksCannotLeaveTheirPage(t *testing.T) {
	for _, u := range []string{WorkURL("A/../b?x=1#y (C, D)"), IMSLPFileURL("x/../y?.pdf")} {
		parsed, err := url.Parse(u)
		if err != nil || parsed.Host != IMSLPHost || parsed.RawQuery != "" || parsed.Fragment != "" || strings.Count(parsed.EscapedPath(), "/") != 2 {
			t.Fatalf("%s escapes its page: %+v", u, parsed)
		}
	}
	c, _ := url.Parse(CPDLSearchURL(`ave verum&title=Evil"`))
	if c.Host != "www.cpdl.org" || c.Query().Get("search") != `ave verum&title=Evil"` || c.Query().Get("title") != "Special:Search" {
		t.Fatalf("cpdl url: %s", c)
	}
}

// withIMSLP points the client's IMSLP API at a test server.
func withIMSLP(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	old := imslpAPI
	imslpAPI = srv.URL + "/api.php"
	t.Cleanup(func() { imslpAPI = old })
	c := NewClient("test")
	c.hc.Transport = srv.Client().Transport
	return c
}

func TestIMSLPSearchResolvesRedirectsInOrder(t *testing.T) {
	c := withIMSLP(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Header.Get("User-Agent") != "test" || q.Get("format") != "json" {
			t.Errorf("request: %s %s", r.Header.Get("User-Agent"), r.URL)
		}
		if q.Get("list") == "search" {
			_, _ = w.Write([]byte(`{"query":{"search":[
				{"title":"Moonlight sonata","snippet":"#REDIRECT [[Piano Sonata No.14 (Beethoven, Ludwig van)]]"},
				{"title":"Theme from Moonlight Sonata (León, Ramón)","snippet":"|Work Title=Theme"},
				{"title":"Piano Sonata No.14 (Beethoven, Ludwig van)","snippet":"…"}]}}`))
			return
		}
		if q.Get("titles") != "Moonlight sonata" || q.Get("redirects") != "1" {
			t.Errorf("redirect lookup: %s", r.URL)
		}
		_, _ = w.Write([]byte(`{"query":{"redirects":[{"from":"Moonlight sonata","to":"Piano Sonata No.14 (Beethoven, Ludwig van)"}]}}`))
	})
	works, err := c.IMSLPSearch(context.Background(), "moonlight", 12)
	if err != nil {
		t.Fatal(err)
	}
	if len(works) != 2 || works[0].Name != "Piano Sonata No.14" || works[0].Composer != "Ludwig van Beethoven" || works[1].Composer != "Ramón León" {
		t.Fatalf("works: %+v", works)
	}
}

func TestIMSLPWorkMissingAndBadAnswers(t *testing.T) {
	answer := `{"error":{"code":"missingtitle"}}`
	c := withIMSLP(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(answer)) })
	if _, err := c.IMSLPWork(context.Background(), "Nope"); !errors.Is(err, ErrNoWork) {
		t.Fatalf("missing page: %v", err)
	}
	answer = "<html>bot check</html>"
	if _, err := c.IMSLPWork(context.Background(), "X"); err == nil {
		t.Fatal("an HTML answer was accepted")
	}
	answer = `{"parse":{"wikitext":{"*":` + jsonString(workWikitext) + `}}}`
	if files, err := c.IMSLPWork(context.Background(), "X"); err != nil || len(files) != 3 {
		t.Fatalf("work: %d files, %v", len(files), err)
	}
}

func jsonString(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	return `"` + r.Replace(s) + `"`
}

func TestMutopiaScoreRefusesRedirectsOffHostAndCaps(t *testing.T) {
	off := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("%PDF-elsewhere"))
	}))
	defer off.Close()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ftp/AbtF/Vocalise1/Vocalise1-let.pdf":
			_, _ = w.Write([]byte("%PDF-1.4 score"))
		case "/ftp/AbtF/moved/moved-let.pdf":
			http.Redirect(w, r, off.URL+"/x.pdf", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := mutopiaBase
	mutopiaBase = srv.URL
	defer func() { mutopiaBase = old }()
	c := NewClient("test")
	c.hc.Transport = srv.Client().Transport

	var buf bytes.Buffer
	if err := c.MutopiaScore(context.Background(), Piece{Dir: "AbtF/", Name: "Vocalise1", LetterPDF: "Vocalise1-let.pdf"}, &buf); err != nil || buf.String() != "%PDF-1.4 score" {
		t.Fatalf("score: %q %v", buf.String(), err)
	}
	buf.Reset()
	if err := c.MutopiaScore(context.Background(), Piece{Dir: "AbtF/", Name: "moved", LetterPDF: "moved-let.pdf"}, &buf); err == nil || buf.Len() != 0 {
		t.Fatalf("followed a redirect off the host: %q %v", buf.String(), err)
	}
	if err := c.MutopiaScore(context.Background(), Piece{Dir: "../", Name: "x", LetterPDF: "x.pdf"}, &buf); err == nil {
		t.Fatal("fetched a piece whose folder isn't a plain name")
	}
	if err := copyCapped(&buf, strings.NewReader("12345"), 4); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("cap: %v", err)
	}
}
