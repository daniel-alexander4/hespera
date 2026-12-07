package gutenberg

import (
	"context"
	"os"
	"testing"
)

// Benchmarks of the queries each Free books page runs, against a REAL catalog.
// They skip unless HESPERA_GUTENBERG_CATALOG names a built catalog file
// (DataDir/gutenberg-catalog.sqlite), so `go test ./...` never runs them. The
// store opens it read-only.
//
// To measure another machine (e.g. the Pi 5), cross-compile the test binary
// and copy it with a catalog:
//
//	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go test -c -o gutenberg.test ./internal/gutenberg
//	HESPERA_GUTENBERG_CATALOG=/tmp/c.sqlite ./gutenberg.test -test.run '^$' -test.bench . -test.benchtime 10x

func benchStore(b *testing.B) *Store {
	b.Helper()
	path := os.Getenv("HESPERA_GUTENBERG_CATALOG")
	if path == "" {
		b.Skip("set HESPERA_GUTENBERG_CATALOG to a built catalog file")
	}
	s := OpenStore(path)
	if !s.Ready() {
		b.Fatalf("no catalog at %s", path)
	}
	b.Cleanup(func() { _ = s.Close() })
	return s
}

// The landing page with an empty cache: what the first visit after a server
// start costs (later visits hit the per-generation cache).
func BenchmarkLandingCold(b *testing.B) {
	path := os.Getenv("HESPERA_GUTENBERG_CATALOG")
	benchStore(b)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := OpenStore(path)
		if _, err := s.Categories(ctx, "en"); err != nil {
			b.Fatal(err)
		}
		_ = s.Close()
	}
}

// One search page: the Authors and Subjects sections plus the first page of
// title matches, as booksFree runs them.
func benchSearch(b *testing.B, q, lang string) {
	s := benchStore(b)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.MatchFacets(ctx, KindAuthor, q, lang, 6); err != nil {
			b.Fatal(err)
		}
		if _, err := s.MatchFacets(ctx, KindSubject, q, lang, 6); err != nil {
			b.Fatal(err)
		}
		if _, _, err := s.SearchTitles(ctx, q, lang, Order{}, 60, 0); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSearchConan(b *testing.B)      { benchSearch(b, "conan", "en") }
func BenchmarkSearchThe(b *testing.B)        { benchSearch(b, "the", "en") }
func BenchmarkSearchTwoLetters(b *testing.B) { benchSearch(b, "sh", "en") }
func BenchmarkSearchAllLangs(b *testing.B)   { benchSearch(b, "howard", "") }

func benchList(b *testing.B, kind, value string, offset int) {
	s := benchStore(b)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := s.ListFacet(ctx, kind, value, "en", Order{}, 60, offset); err != nil {
			b.Fatal(err)
		}
	}
}

// The largest category, first page and near the end.
func BenchmarkListNovelsFirst(b *testing.B) { benchList(b, KindCategory, "Novels", 0) }
func BenchmarkListNovelsDeep(b *testing.B)  { benchList(b, KindCategory, "Novels", 18000) }
