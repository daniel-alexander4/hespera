package web

import (
	"bytes"
	"html/template"
	"strconv"
	"strings"
	"testing"

	"hespera/internal/config"
)

// windowText renders Window as text: [n] is this page, … a gap.
func windowText(p pageNav) string {
	var parts []string
	for _, it := range p.Window() {
		switch {
		case it.Gap:
			parts = append(parts, "…")
		case it.Current:
			parts = append(parts, "["+strconv.Itoa(it.N)+"]")
		default:
			parts = append(parts, strconv.Itoa(it.N))
		}
	}
	return strings.Join(parts, " ")
}

func TestPagerWindowNumbersTheNearbyPagesAndBothEnds(t *testing.T) {
	cases := map[[2]int]string{
		{1, 1}:     "[1]",
		{1, 5}:     "[1] 2 3 4 5",
		{6, 120}:   "1 … 4 5 [6] 7 8 … 120",
		{1, 120}:   "[1] 2 3 … 120",
		{120, 120}: "1 … 118 119 [120]",
		{4, 120}:   "1 2 3 [4] 5 6 … 120",
		{5, 120}:   "1 2 3 4 [5] 6 7 … 120", // a gap hiding only page 2 shows it instead
		{999, 120}: "1 … 118 119 [120]",     // paginate clamps past the end
	}
	for in, want := range cases {
		nav, _ := paginate(in[0], in[1]*listPageSize, "/x")
		if got := windowText(nav); got != want {
			t.Errorf("page %d of %d = %q, want %q", in[0], in[1], got, want)
		}
	}
}

func TestPagerQueryFieldsKeepTheListsParams(t *testing.T) {
	nav := pageNav{Query: template.URL("category=British+Literature&dir=desc&lang=all&page=9&sort=released&q=a%26b")}
	var got []string
	for _, f := range nav.QueryFields() {
		got = append(got, f.Name+"="+f.Value)
	}
	if strings.Join(got, "|") != "category=British Literature|dir=desc|lang=all|sort=released|q=a&b" {
		t.Fatalf("fields = %q", got)
	}
}

// The pager as every list renders it: numbered pages linked with the list's
// params, the current page marked and not a link, and — past seven pages —
// a go-to form that carries those params as hidden fields.
func TestPaginationPartialJumpsToAnyPage(t *testing.T) {
	h, err := New(Deps{Cfg: config.Config{DataDir: t.TempDir(), MediaRoot: t.TempDir()}, DB: openTestDB(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Shutdown)
	<-h.displayBootDone
	render := func(nav pageNav) string {
		var buf bytes.Buffer
		if err := h.tpls["books_free.html"].ExecuteTemplate(&buf, "pagination", nav); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	nav, _ := paginate(6, 120*listPageSize, "/books/free")
	nav.Query = template.URL("category=Novels&sort=released&dir=desc")
	out := render(nav)
	for _, want := range []string{
		`href="/books/free?category=Novels&amp;sort=released&amp;dir=desc&page=120" aria-label="Page 120">120</a>`,
		`href="/books/free?category=Novels&amp;sort=released&amp;dir=desc&page=4" aria-label="Page 4">4</a>`,
		`<span class="btn btn-sm pagination-current" aria-current="page">6</span>`,
		`<form class="pagination-jump" method="get" action="/books/free">`,
		`<input type="hidden" name="category" value="Novels" />`,
		`<input type="hidden" name="sort" value="released" />`,
		`name="page" class="input" min="1" max="120" value="6"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("pager lacks %s", want)
		}
	}
	if strings.Contains(out, `page=6" aria-label`) {
		t.Error("the current page is a link")
	}
	// A short list numbers every page and needs no go-to box.
	nav, _ = paginate(2, 5*listPageSize, "/music/albums")
	if out := render(nav); strings.Contains(out, "pagination-jump") || !strings.Contains(out, `aria-label="Page 5">5</a>`) {
		t.Errorf("5-page pager: jump box shown or page 5 missing")
	}
}
