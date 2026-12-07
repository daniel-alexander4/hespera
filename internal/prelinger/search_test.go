package prelinger

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hespera/internal/iarchive"
)

func TestSearchPassesTheOrderToTheArchive(t *testing.T) {
	var sorts, queries []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sorts = append(sorts, strings.Join(r.URL.Query()["sort[]"], "|"))
		queries = append(queries, r.URL.Query().Get("q"))
		w.Write([]byte(`{"response":{"numFound":1,"docs":[{"identifier":"Doctorin1946","title":"Doctor in Industry","year":"1946","downloads":9}]}}`))
	}))
	t.Cleanup(srv.Close)
	ia := iarchive.NewClientAt(srv.URL, "Hespera/test")
	ia.Transport(srv.Client().Transport)
	c := &Client{IA: ia}
	got, total, err := c.Search(context.Background(), "doctor", iarchive.SortParam("title", false), 60, 2)
	if err != nil || total != 1 || len(got) != 1 || got[0].Year != "1946" {
		t.Fatalf("search: %v %d %v", got, total, err)
	}
	if _, _, err := c.Search(context.Background(), "", "", 60, 1); err != nil {
		t.Fatal(err)
	}
	if want := []string{"titleSorter asc|downloads desc", "downloads desc"}; strings.Join(sorts, ",") != strings.Join(want, ",") {
		t.Fatalf("sort[] = %q, want %q", sorts, want)
	}
	if !strings.Contains(queries[0], Filter) {
		t.Fatalf("the search left the public-domain filter: %q", queries[0])
	}
}
