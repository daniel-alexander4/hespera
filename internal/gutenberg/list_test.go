package gutenberg

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLifespanReadsTheCatalogsForms(t *testing.T) {
	for _, tc := range []struct {
		author string
		text   string
		born   int
		has    bool
	}{
		{"Austen, Jane, 1775-1817", "1775–1817", 1775, true},
		{"Howard, Robert E. (Robert Ervin), 1906-1936", "1906–1936", 1906, true},
		{"Smith, Ann, 1800?-1870", "1800?–1870", 1800, true},
		{"Doe, John, ?-1850", "?–1850", 0, false},
		{"Doe, Jane, 1801-?", "1801–?", 1801, true},
		{"Living, Person, 1950-", "1950–", 1950, true},
		{"Plato, 428? BCE-348? BCE", "428?–348? BCE", -428, true},
		{"Confucius, 551 BCE-479 BCE", "551–479 BCE", -551, true},
		{"Augustus, Emperor of Rome, 63 BCE-14", "63 BCE–14", -63, true},
		{"Anonymous", "", 0, false},
		{"United States. Army", "", 0, false},
		{"Marie, de France, active 12th century", "", 0, false},
		{"Somebody, 12345", "", 0, false},
		{"Nobody, A.", "", 0, false},
		{"Unsure, Who, ?-?", "", 0, false},
	} {
		text, born, has := Lifespan(tc.author)
		if text != tc.text || born != tc.born || has != tc.has {
			t.Errorf("Lifespan(%q) = %q, %d, %v; want %q, %d, %v", tc.author, text, born, has, tc.text, tc.born, tc.has)
		}
	}
}

func TestIssuedYear(t *testing.T) {
	for in, want := range map[string]string{
		"1998-06-01": "1998", "2013": "2013", "": "", "n/a": "", "19980601": "", "19x8-01-01": "",
	} {
		if got := IssuedYear(in); got != want {
			t.Errorf("IssuedYear(%q) = %q, want %q", in, got, want)
		}
	}
}

// orderFixture: one category, three pages of two, the columns' orders all
// different from the title order, and empties in each sortable column.
const orderFixture = fixtureHeader +
	`1,Text,2001-05-01,Alpha,en,"Austen, Jane, 1775-1817",Courtship -- Fiction,PR,Category: Mix` + "\n" +
	`2,Text,1999-01-01,Bravo,en,"Plato, 428? BCE-348? BCE",Philosophy,PR,Category: Mix` + "\n" +
	`3,Text,,Charlie,en,"Doe, John, ?-1850",,PR,Category: Mix` + "\n" +
	`4,Text,2020-12-31,Delta,en,"Smith, Ann, 1800?-1870; Jones, Bob, 1810-1880",Poetry; Verse,PR,Category: Mix` + "\n" +
	`5,Text,2010-07-04,Echo,en,"Christy, Howard Chandler, 1872-1952 [Illustrator]; Brown, Zed, 1900-1950",Art,PR,Category: Mix` + "\n" +
	`6,Text,2005-03-03,Foxtrot,en,,Nothing,PR,Category: Mix` + "\n"

func orderedIDs(t *testing.T, s *Store, o Order) []int {
	t.Helper()
	var ids []int
	for off := 0; ; off += 2 {
		cards, total, err := s.ListFacet(context.Background(), KindCategory, "Mix", "", o, 2, off)
		if err != nil || total != 6 {
			t.Fatalf("ListFacet(%+v) = total %d, %v", o, total, err)
		}
		for _, c := range cards {
			ids = append(ids, c.ID)
		}
		if off+2 >= total {
			return ids
		}
	}
}

func TestStoreOrdersTheWholeListWithEmptiesLast(t *testing.T) {
	s := OpenStore(filepath.Join(t.TempDir(), "c.sqlite"))
	t.Cleanup(func() { _ = s.Close() })
	if _, _, err := s.Replace(context.Background(), gz(t, orderFixture)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		o    Order
		want []int
	}{
		{Order{}, []int{1, 2, 3, 4, 5, 6}},
		{Order{Key: "title", Desc: true}, []int{6, 5, 4, 3, 2, 1}},
		// Released: newest first, the book with no Issued last either way.
		{Order{Key: "released", Desc: true}, []int{4, 5, 6, 1, 2, 3}},
		{Order{Key: "released"}, []int{2, 1, 6, 5, 4, 3}},
		// Lived: by birth year, BCE before CE; no birth year (Doe's "?",
		// Foxtrot's no author) last either way, by author then title.
		{Order{Key: "lived"}, []int{2, 1, 4, 5, 3, 6}},
		{Order{Key: "lived", Desc: true}, []int{5, 4, 1, 2, 3, 6}},
		// Author: surname order on the stored first credited author; the
		// illustrator never stands in for Brown. No author sorts last.
		{Order{Key: "author"}, []int{1, 5, 3, 2, 4, 6}},
		{Order{Key: "author", Desc: true}, []int{4, 2, 3, 5, 1, 6}},
	} {
		if got := orderedIDs(t, s, tc.o); !slices.Equal(got, tc.want) {
			t.Errorf("%+v = %v, want %v", tc.o, got, tc.want)
		}
	}
	// An order applies to a search too, and replaces its prefix-first order.
	got, _, err := s.SearchTitles(context.Background(), "o", "", Order{Key: "released", Desc: true}, 10, 0)
	if err != nil || len(got) != 3 || got[0].ID != 5 || got[1].ID != 6 || got[2].ID != 2 {
		t.Fatalf("SearchTitles by released = %+v, %v", got, err)
	}
	c, err := s.Book(context.Background(), 4)
	if err != nil || c.Issued != "2020-12-31" || c.Subject != "Poetry" {
		t.Fatalf("Book(4) = %+v, %v (Issued kept, first subject)", c, err)
	}
}

// TestOldCatalogGetsTheNewColumns: a catalog file built before Issued was kept
// still opens and answers every query (the new columns empty), says it needs
// a refill, and a Replace fills them.
func TestOldCatalogGetsTheNewColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.sqlite")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE books (id INTEGER PRIMARY KEY, title TEXT NOT NULL, author TEXT NOT NULL, language TEXT NOT NULL)`,
		`CREATE TABLE facets (kind TEXT NOT NULL, value TEXT NOT NULL, book_id INTEGER NOT NULL)`,
		`INSERT INTO books VALUES (1342, 'Pride and Prejudice', 'Austen, Jane, 1775-1817', 'en')`,
		`INSERT INTO facets VALUES ('category', 'Novels', 1342)`,
	} {
		if _, err := old.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	_ = old.Close()

	s := OpenStore(path)
	t.Cleanup(func() { _ = s.Close() })
	if !s.Ready() || !s.NeedsRefill() {
		t.Fatalf("old catalog: ready %v, needs refill %v; want both", s.Ready(), s.NeedsRefill())
	}
	for _, o := range []Order{{}, {Key: "released", Desc: true}, {Key: "lived"}} {
		cards, total, err := s.ListFacet(context.Background(), KindCategory, "Novels", "en", o, 10, 0)
		if err != nil || total != 1 || cards[0].Issued != "" {
			t.Fatalf("old catalog ListFacet(%+v) = %+v, %d, %v", o, cards, total, err)
		}
	}
	// Reopening the upgraded-but-unfilled file still says it needs a refill.
	again := OpenStore(path)
	if !again.NeedsRefill() {
		t.Fatal("a reopened, unfilled old catalog stopped asking for a refill")
	}
	_ = again.Close()

	csv := fixtureHeader + `1342,Text,1998-06-01,Pride and Prejudice,en,"Austen, Jane, 1775-1817",Courtship -- Fiction,PR,Category: Novels` + "\n"
	if _, _, err := s.Replace(context.Background(), gz(t, csv)); err != nil {
		t.Fatal(err)
	}
	if s.NeedsRefill() {
		t.Fatal("still needs a refill after Replace")
	}
	cards, _, err := s.ListFacet(context.Background(), KindCategory, "Novels", "en", Order{}, 10, 0)
	if err != nil || len(cards) != 1 || cards[0].Issued != "1998-06-01" || cards[0].Subject != "Courtship -- Fiction" {
		t.Fatalf("after Replace = %+v, %v", cards, err)
	}
	if fresh := OpenStore(path); fresh.NeedsRefill() {
		t.Fatal("a rebuilt catalog asks for a refill on reopen")
	} else {
		_ = fresh.Close()
	}
}

func TestParseCatalogKeepsIssued(t *testing.T) {
	var got []string
	_, err := ParseCatalog(gz(t, orderFixture), func(b Book) error {
		got = append(got, fmt.Sprint(b.ID, "=", b.Issued))
		return nil
	})
	if err != nil || strings.Join(got, " ") != "1=2001-05-01 2=1999-01-01 3= 4=2020-12-31 5=2010-07-04 6=2005-03-03" {
		t.Fatalf("Issued = %v, %v", got, err)
	}
}
