package sheetmusic

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rec is one catalog record in the file's line order (see the f* constants).
type rec struct {
	id                                                 int
	dir, name, letter, preview                         string
	title, composer, opus, instruments, style, licence string
}

func (r rec) lines() []string {
	l := make([]string, 32)
	l[fID] = fmt.Sprint(r.id)
	l[fDir], l[fName] = r.dir, r.name
	l[fLy], l[fMidi] = r.name+".ly", r.name+".mid"
	l[fA4PS], l[fLetPS] = r.name+"-a4.ps.gz", r.name+"-let.ps.gz"
	l[fA4PDF] = strings.Replace(r.letter, "-let", "-a4", 1)
	l[fLetPDF], l[fPreview] = r.letter, r.preview
	l[fPreviewH], l[fPreviewW] = "0", "0"
	l[fTitle], l[fComposer], l[fOpus] = r.title, r.composer, r.opus
	l[fFor], l[fStyle], l[fLicence] = r.instruments, r.style, r.licence
	l[23] = fmt.Sprintf("Mutopia-2020/01/01-%d", r.id)
	return l
}

// BuildCatalog writes records in musiccache.dat's layout: a 12-digit offset
// line, a jump table, then the records.
func BuildCatalog(recs ...rec) []byte {
	table := "0001:0000000\n0002:*******\n"
	var body strings.Builder
	for _, r := range recs {
		body.WriteString(recordSep)
		body.WriteString(strings.Join(r.lines(), "\n") + "\n")
	}
	off := 13 + len(table)
	return []byte(fmt.Sprintf("%012d\n", off) + table + body.String())
}

func fixture() []rec {
	return []rec{
		{id: 2247, dir: "AbtF/", name: "Vocalise1", letter: "Vocalise1-let.pdf", preview: "Vocalise1-preview.svg",
			title: "Vocalise № 1", composer: "F. Abt (1819–1885)", instruments: "Voice, Piano", style: "Romantic", licence: "Public Domain"},
		{id: 359, dir: "BachJS/BWV1007/", name: "cs1", letter: "cs1-let-pdfs.zip", preview: "cs1-preview.png",
			title: "Cello Suite No. 1", composer: "J. S. Bach (1685–1750)", opus: "BWV 1007", instruments: "Cello", style: "Baroque", licence: "Creative Commons Attribution 4.0"},
		{id: 12, dir: "BachJS/", name: "air", letter: "air-let.pdf",
			title: `"Air" on the G String`, composer: "J. S. Bach (1685–1750)", instruments: "Piano", style: "Baroque", licence: "Public Domain"},
		{id: 13, dir: "BachJS/", name: "inv1", letter: "inv1-let.pdf",
			title: "Breitkopf &amp; Härtel Invention", composer: "J. S. Bach (1685–1750)", instruments: "Piano", style: "Baroque"},
		// Hostile or broken records: skipped, never fatal.
		{id: 666, dir: "../../etc/", name: "passwd", letter: "x-let.pdf", title: "Escape"},
		{id: 667, dir: "EvilE/", name: "..", letter: "x-let.pdf", title: "Dotdot"},
		{id: 668, dir: "EvilE/", name: "x", letter: "x.exe", title: "Not a score"},
		{id: 669, dir: "https://evil/", name: "x", letter: "x-let.pdf", title: "Scheme"},
		{id: 2247, dir: "AbtF/", name: "dup", letter: "dup-let.pdf", title: "Duplicate id"},
	}
}

func TestParseCatalogKeepsGoodRecordsAndSkipsHostileOnes(t *testing.T) {
	pieces, skipped, err := ParseCatalog(BuildCatalog(fixture()...))
	if err != nil {
		t.Fatal(err)
	}
	if len(pieces) != 4 || skipped != 5 {
		t.Fatalf("got %d pieces, %d skipped; want 4 and 5", len(pieces), skipped)
	}
	cat := NewCatalog(pieces)
	p, ok := cat.Piece(13)
	if !ok || p.Title != "Breitkopf & Härtel Invention" {
		t.Fatalf("HTML entities should be decoded: %+v", p)
	}
	if p, _ := cat.Piece(359); !p.Zipped() || p.ComposerName() != "J. S. Bach" {
		t.Fatalf("zipped piece / composer name: %+v zipped=%v name=%q", p, p.Zipped(), p.ComposerName())
	}
	for _, id := range []int{666, 667, 668, 669} {
		if _, ok := cat.Piece(id); ok {
			t.Fatalf("hostile record %d was kept", id)
		}
	}
}

func TestParseCatalogRefusesGarbage(t *testing.T) {
	for name, data := range map[string]string{
		"empty":     "",
		"no offset": "hello\nworld\n",
		"past end":  "000000099999\n",
		"no pieces": fmt.Sprintf("%012d\n", 13),
		"html page": "<!DOCTYPE html><html>...</html>\n",
	} {
		if _, _, err := ParseCatalog([]byte(data)); err == nil {
			t.Fatalf("%s: parsed", name)
		}
	}
}

func TestCatalogSearchListsAndFacets(t *testing.T) {
	pieces, _, _ := ParseCatalog(BuildCatalog(fixture()...))
	cat := NewCatalog(pieces)

	// Sorted past leading punctuation: "Air" files under A, ahead of Breitkopf.
	all, total := cat.Search("bach", 10, 0)
	if total != 3 || all[0].ID != 12 {
		t.Fatalf("search bach: total %d, first %+v", total, all[0])
	}
	// A title-prefix match comes ahead of a composer/instrument match.
	got, _ := cat.Search("cello", 10, 0)
	if len(got) != 1 || got[0].ID != 359 {
		t.Fatalf("search cello: %+v", got)
	}
	if got, total := cat.Search("bwv 1007", 10, 0); total != 1 || got[0].ID != 359 {
		t.Fatalf("opus search: %d %+v", total, got)
	}
	if _, total := cat.Search("bach", 1, 5); total != 3 {
		t.Fatalf("paging past the end keeps the total: %d", total)
	}
	list, total := cat.List(KindStyle, "Baroque", 2, 0)
	if total != 3 || len(list) != 2 {
		t.Fatalf("style list: %d/%d", len(list), total)
	}
	styles := cat.Facets(KindStyle)
	if styles[0].Value != "Baroque" || styles[0].Count != 3 {
		t.Fatalf("facets largest first: %+v", styles)
	}
	if f := cat.MatchFacets(KindComposer, "bach", 6); len(f) != 1 || f[0].Count != 3 {
		t.Fatalf("composer facet: %+v", f)
	}
}

// TestSearchPutsTitlePrefixMatchesFirst: "A Cello Duet" sorts ahead of
// "Cello Suite" by title, but a search for "cello" lists the title that
// starts with it first, then the rest by title.
func TestSearchPutsTitlePrefixMatchesFirst(t *testing.T) {
	cat := NewCatalog([]Piece{
		{ID: 1, Title: "Cello Suite"},
		{ID: 2, Title: "A Cello Duet"},
		{ID: 3, Title: "Air", Instruments: "Cello"},
	})
	got, _ := cat.Search("cello", 10, 0)
	if len(got) != 3 || got[0].ID != 1 || got[1].ID != 2 || got[2].ID != 3 {
		t.Fatalf("order: %+v", got)
	}
}

func TestRelPathStaysOneComponentPerPart(t *testing.T) {
	safe := func(s, fallback string) string {
		s = strings.NewReplacer("/", " ", "\\", " ", "..", "").Replace(s)
		if strings.TrimSpace(s) == "" {
			return fallback
		}
		return strings.TrimSpace(s)
	}
	p := Piece{ID: 7, Title: "../../x", Composer: "a/b (1900–1950)", LetterPDF: "x-let.pdf"}
	got := RelPath(p, safe)
	if got[0] != Folder || got[1] != "a b" || got[2] != "x (mutopia-7).pdf" {
		t.Fatalf("RelPath = %q", got)
	}
	p.LetterPDF = "x-let-pdfs.zip"
	if got := RelPath(p, safe); strings.HasSuffix(got[2], ".pdf") {
		t.Fatalf("a zipped piece lands as a folder: %q", got)
	}
}

func TestStoreReplaceAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mutopia-catalog.dat")
	s := OpenStore(path)
	if s.Ready() || s.Catalog() != nil {
		t.Fatal("ready before any catalog")
	}
	if _, _, err := s.Replace([]byte("garbage")); err == nil || s.Ready() {
		t.Fatal("a bad catalog was accepted")
	}
	n, _, err := s.Replace(BuildCatalog(fixture()...))
	if err != nil || n != 4 || !s.Ready() {
		t.Fatalf("replace: %d %v", n, err)
	}
	// A later bad download leaves the good catalog serving.
	if _, _, err := s.Replace([]byte("<html>")); err == nil || s.Catalog().Len() != 4 {
		t.Fatal("a failed refresh dropped the catalog")
	}
	if again := OpenStore(path); !again.Ready() || again.Catalog().Len() != 4 {
		t.Fatal("the saved catalog didn't reopen")
	}
	if _, err := os.Stat(path + ".building"); !os.IsNotExist(err) {
		t.Fatal("temp file left behind")
	}
}

// TestRealMutopiaCatalog parses the real catalog file when one is named
// (HESPERA_MUTOPIA_CATALOG=<path to musiccache.dat>); it is skipped otherwise,
// so the suite never needs the network.
func TestRealMutopiaCatalog(t *testing.T) {
	path := os.Getenv("HESPERA_MUTOPIA_CATALOG")
	if path == "" {
		t.Skip("HESPERA_MUTOPIA_CATALOG not set")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pieces, skipped, err := ParseCatalog(data)
	if err != nil {
		t.Fatal(err)
	}
	zipped := 0
	for _, p := range pieces {
		if p.Zipped() {
			zipped++
		}
	}
	t.Logf("%d pieces, %d skipped, %d zipped, %d styles", len(pieces), skipped, zipped, len(NewCatalog(pieces).Facets(KindStyle)))
	if skipped != 0 {
		t.Errorf("%d real records skipped", skipped)
	}
}
