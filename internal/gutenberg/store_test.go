package gutenberg

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

const storeFixture = fixtureHeader +
	`42183,Text,2013,Queen of the Black Coast,en,"Howard, Robert E. (Robert Ervin), 1906-1936",Conan (Fictitious character) -- Fiction,PS,Category: Short Stories` + "\n" +
	`32759,Text,2010,Red Nails,en,"Howard, Robert E. (Robert Ervin), 1906-1936",Conan (Fictitious character) -- Fiction,PS,Category: Short Stories` + "\n" +
	`1342,Text,1998,Pride and Prejudice,en,"Austen, Jane, 1775-1817",Courtship -- Fiction,PR,Category: Novels` + "\n" +
	`2000,Text,1999,Le Conan français,fr,"Howard, Robert E. (Robert Ervin), 1906-1936",Conan (Fictitious character) -- Fiction,PS,Category: Short Stories` + "\n" +
	`3000,Text,1999,100% Pure_Fun,en,"Nobody, A.",Fun,PS,Category: Humour` + "\n"

func builtStore(t *testing.T) *Store {
	t.Helper()
	s := OpenStore(filepath.Join(t.TempDir(), "gutenberg.sqlite"))
	t.Cleanup(func() { _ = s.Close() })
	if s.Ready() {
		t.Fatal("a store with no file must not be ready")
	}
	books, skipped, err := s.Replace(context.Background(), gz(t, storeFixture))
	if err != nil || books != 5 || skipped != 0 {
		t.Fatalf("Replace = %d books, %d skipped, %v", books, skipped, err)
	}
	if !s.Ready() || s.RefreshedAt().IsZero() {
		t.Fatal("store not ready after Replace")
	}
	return s
}

func TestStoreQueries(t *testing.T) {
	s := builtStore(t)
	ctx := context.Background()

	cats, err := s.Categories(ctx, "en")
	if err != nil || len(cats) != 3 || cats[0].Value != "Short Stories" || cats[0].Count != 2 {
		t.Fatalf("Categories(en) = %+v, %v (largest first, French book excluded)", cats, err)
	}
	all, _ := s.Categories(ctx, "")
	if all[0].Count != 3 {
		t.Fatalf("Categories(all) = %+v, want the French book counted", all)
	}

	authors, err := s.MatchFacets(ctx, KindAuthor, "howard", "en", 6)
	if err != nil || len(authors) != 1 || authors[0].Count != 2 {
		t.Fatalf("MatchFacets(author) = %+v, %v", authors, err)
	}
	subjects, _ := s.MatchFacets(ctx, KindSubject, "conan", "en", 6)
	if len(subjects) != 1 || subjects[0].Value != "Conan (Fictitious character) -- Fiction" {
		t.Fatalf("MatchFacets(subject) = %+v", subjects)
	}

	cards, total, err := s.ListFacet(ctx, KindAuthor, authors[0].Value, "en", Order{}, 60, 0)
	if err != nil || total != 2 || cards[0].Title != "Queen of the Black Coast" || cards[1].Title != "Red Nails" {
		t.Fatalf("ListFacet = %+v total %d, %v (by title)", cards, total, err)
	}

	titles, total, _ := s.SearchTitles(ctx, "red", "en", Order{}, 60, 0)
	if total != 1 || titles[0].ID != 32759 {
		t.Fatalf("SearchTitles(red) = %+v", titles)
	}
	// A typed % or _ is a character, not a wildcard.
	if _, total, _ := s.SearchTitles(ctx, "%", "", Order{}, 60, 0); total != 1 {
		t.Fatalf("SearchTitles(%%) matched %d, want only the title containing %%", total)
	}
	if _, total, _ := s.SearchTitles(ctx, "n_", "", Order{}, 60, 0); total != 0 {
		t.Fatalf("SearchTitles(n_) matched %d, want 0 (_ is literal; as a wildcard it matches \"Queen of\")", total)
	}

	b, err := s.Book(ctx, 1342)
	if err != nil || b.Author != "Austen, Jane, 1775-1817" {
		t.Fatalf("Book = %+v, %v", b, err)
	}
	if _, err := s.Book(ctx, 999999); err == nil {
		t.Fatal("unknown ebook must be an error")
	}
}

func TestStoreFailedRefreshKeepsTheOldCatalog(t *testing.T) {
	s := builtStore(t)
	_, _, err := s.Replace(context.Background(), gz(t, "Text#,Type\n1,Text\n"))
	if !errors.Is(err, ErrHeader) {
		t.Fatalf("Replace(bad) = %v, want ErrHeader", err)
	}
	if _, err := s.Book(context.Background(), 1342); err != nil {
		t.Fatalf("old catalog gone after a failed refresh: %v", err)
	}
}

func TestStoreQueriesBeforeACatalog(t *testing.T) {
	s := OpenStore(filepath.Join(t.TempDir(), "none.sqlite"))
	if _, err := s.Categories(context.Background(), "en"); !errors.Is(err, ErrNoCatalog) {
		t.Fatalf("err = %v, want ErrNoCatalog", err)
	}
}

// TestStoreCategoryCacheFollowsARefresh: the counts are cached per catalog, so
// a refresh must drop them — stale counts would outlive the catalog they
// described.
func TestStoreCategoryCacheFollowsARefresh(t *testing.T) {
	s := builtStore(t)
	ctx := context.Background()
	before, err := s.Categories(ctx, "")
	if err != nil || len(before) == 0 {
		t.Fatalf("Categories = %v, %v", before, err)
	}
	csv := fixtureHeader + "\n" + `9,Text,2000,Only One,en,"A, B",S,PS,Category: Solo` + "\n"
	if _, _, err := s.Replace(ctx, gz(t, csv)); err != nil {
		t.Fatal(err)
	}
	after, err := s.Categories(ctx, "")
	if err != nil || len(after) != 1 || after[0].Value != "Solo" || after[0].Count != 1 {
		t.Fatalf("after refresh Categories = %+v, %v; want just Solo×1", after, err)
	}
	// A caller mutating a cached result must not corrupt the cache.
	hit, _ := s.Categories(ctx, "")
	hit[0].Count = 99
	if again, _ := s.Categories(ctx, ""); again[0].Count != 1 {
		t.Fatalf("cache shared its slice with a caller: %+v", again)
	}
}

// TestStoreTitleSortSkipsLeadingPunctuation: a quote- or ellipsis-led title
// files under its first word, and articles are kept (the app-wide convention).
func TestStoreTitleSortSkipsLeadingPunctuation(t *testing.T) {
	csv := fixtureHeader + "\n" +
		`1,Text,2000,"""Hey Ma, Where's Willie?""",en,"A, B",S,PS,Category: Mix` + "\n" +
		`2,Text,2000,...After a Few Words...,en,"A, B",S,PS,Category: Mix` + "\n" +
		`3,Text,2000,Zebra Days,en,"A, B",S,PS,Category: Mix` + "\n" +
		`4,Text,2000,Apple Season,en,"A, B",S,PS,Category: Mix` + "\n" +
		`5,Text,2000,'Mid Pleasures,en,"A, B",S,PS,Category: Mix` + "\n" +
		`6,Text,2000,The Ballad,en,"A, B",S,PS,Category: Mix` + "\n"
	s := OpenStore(filepath.Join(t.TempDir(), "c.sqlite"))
	t.Cleanup(func() { _ = s.Close() })
	if _, _, err := s.Replace(context.Background(), gz(t, csv)); err != nil {
		t.Fatal(err)
	}
	got, _, err := s.ListFacet(context.Background(), KindCategory, "Mix", "", Order{}, 60, 0)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, c := range got {
		titles = append(titles, c.Title)
	}
	want := []string{"...After a Few Words...", "Apple Season", `"Hey Ma, Where's Willie?"`, "'Mid Pleasures", "The Ballad", "Zebra Days"}
	if strings.Join(titles, "|") != strings.Join(want, "|") {
		t.Fatalf("order =\n %q\nwant\n %q", titles, want)
	}
	// Search orders the same way within its prefix-match tier.
	got, _, err = s.SearchTitles(context.Background(), "e", "", Order{}, 60, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < 2 || got[0].Title != "...After a Few Words..." {
		t.Fatalf("search order starts %q", got[0].Title)
	}
}
