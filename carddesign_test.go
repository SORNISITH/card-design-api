package carddesignapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"html"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	dbconnector "github.com/SORNISITH/db-connector"
	"github.com/gin-gonic/gin"
)

func eachDatabase(t *testing.T, test func(t *testing.T, db *sql.DB, dialect string)) {
	gin.SetMode(gin.TestMode)
	for dialect, dsn := range map[string]string{"sqlite": filepath.Join(t.TempDir(), "a.db"), "postgres": os.Getenv("CARD_POSTGRES_DSN"), "mysql": os.Getenv("CARD_MYSQL_DSN")} {
		t.Run(dialect, func(t *testing.T) {
			if dsn == "" {
				t.Skip("no database")
			}
			db, err := dbconnector.Open(t.Context(), dbconnector.Config{Dialect: dbconnector.Dialect(dialect), DSN: dsn})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			_, _ = db.DB.Exec("DROP TABLE IF EXISTS nz_cards")
			_, _ = db.DB.Exec("DROP TABLE IF EXISTS nz_cards_shelf")
			_, _ = db.DB.Exec("DROP TABLE IF EXISTS nz_cards_links")
			test(t, db.DB, dialect)
		})
	}
}

func TestCards(t *testing.T) {
	eachDatabase(t, func(t *testing.T, db *sql.DB, dialect string) {
		r, saved := gin.New(), 0
		m := New(Config{DB: db, Dialect: dialect, Router: r, Keep: 2, OnSave: func(context.Context, Card) { saved++ }, Start: Design{Layers: []Layer{{Kind: "text", Text: "Hi {guest}", W: 50}}},
			Allow: func(c *gin.Context, id string) (Access, bool) {
				who := c.Query("as")
				return Access{Designer: who == "shop", Premium: who == "vip", Values: map[string]string{"guest": "Ann"}}, who != "" && id == "e1"
			}})
		if err := m.Init(); err != nil {
			t.Fatal(err)
		}
		call := func(method, path, body string, status int) string {
			t.Helper()
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(method, "/api/cards/"+path, strings.NewReader(body)))
			if w.Code != status {
				t.Errorf("%s %s %s: %d, want %d: %s", method, path, body, w.Code, status, w.Body)
			}
			return w.Body.String()
		}
		call("GET", "e1", "", 404)
		call("GET", "e2?as=ann", "", 404)
		call("PUT", "e1", `{}`, 404)
		if text := call("GET", "e1?as=ann", "", 200); !strings.Contains(text, "Hi {guest}") || !strings.Contains(text, `"version":0`) {
			t.Error(text)
		}
		good := `"design":{"color":"#ffeedd","layers":[{"kind":"text","text":"</script><b>{guest}","w":50},{"kind":"picture","url":"/api/files/AB_C?w=800","w":100,"fill":true}]}`
		call("PUT", "e1?as=ann", `{`+good+`}`, 200)
		call("PUT", "e1?as=ann", `{`+good+`}`, 409)
		call("PUT", "e1?as=ann", `{"version":1,"code":"<script>",`+good+`}`, 403)
		for _, wrong := range []string{`{"kind":"picture","url":"https://evil.example.com/a","w":9}`, `{"kind":"picture","url":"/api/files/../../x","w":9}`, `{"kind":"picture","url":"javascript:alert(1)","w":9}`, `{"kind":"html","w":9}`, `{"kind":"text","w":0}`, `{"kind":"text","w":9,"x":1e9}`,
			`{"kind":"text","w":9,"color":"red;}"}`, `{"kind":"text","w":9,"font":"a;b"}`, `{"kind":"text","w":9,"motion":"x"}`, `{"kind":"text","w":9,"text":"` + strings.Repeat("a", maxText+1) + `"}`} {
			call("PUT", "e1?as=ann", `{"version":1,"design":{"color":"#ffffff","layers":[`+wrong+`]}}`, 400)
		}
		call("PUT", "e1?as=ann", `{"version":1,"design":{"color":"url(x)"}}`, 400)
		for _, wrong := range []string{`"look":"url(x)"`, `"color2":"red"`, `"pages":[{"color":"red"}]`, `"pages":[{"layers":[{"kind":"picture","url":"https://evil.example.com/a","w":9}]}]`, `"pages":[{"layers":[{"kind":"text","w":9,"look":"x"}]}]`,
			`"pages":[{"layers":[{"kind":"picture","url":"/api/files/A","w":9,"shape":"x\""}]}]`, `"song":{"url":"https://evil.example.com/a.mp3"}`, `"layers":[{"kind":"text","w":9,"zoom":0.5}]`, `"layers":[{"kind":"text","w":9,"aim_y":51}]`, `"pages":[` + strings.Repeat("{},", maxPages-1) + `{}]`} {
			call("PUT", "e1?as=ann", `{"version":1,"design":{"color":"#ffffff",`+wrong+`}}`, 400)
		}
		page, err := m.Show(t.Context(), "e1", map[string]string{"guest": "</script>Bo"})
		if err != nil || strings.Count(string(page), "</script>") != 1 {
			t.Error(page, err)
		}
		if used, err := m.Uses(t.Context(), "/api/files/AB_C"); !used || err != nil {
			t.Error("the file is used", err)
		}
		if used, err := m.Uses(t.Context(), "/api/files/ABxC"); used || err != nil {
			t.Error("the file is not used", err)
		}
		call("PUT", "e1?as=shop", `{"version":1,"code":"<h1 title=\"{{guest}}\">{{guest}}</h1>",`+good+`}`, 200)
		page, err = m.Show(t.Context(), "e1", map[string]string{"guest": `"><img onerror=x>`, "names": `"N`})
		if text := string(page); err != nil || !strings.Contains(text, `sandbox="allow-scripts"`) || strings.Contains(text, "allow-same-origin") || strings.Contains(text, "<img") || strings.Contains(text, "&lt;img") || strings.Contains(text, `"N"`) {
			t.Error(page, err)
		}
		frame := html.UnescapeString(regexp.MustCompile(`src="/api/cards/([^"]+)"`).FindStringSubmatch(string(page))[1])
		if text := call("GET", frame, "", 200); text != `<h1 title="&#34;&gt;&lt;img onerror=x&gt;">&#34;&gt;&lt;img onerror=x&gt;</h1>` {
			t.Error(text)
		}
		call("GET", frame+"0", "", 404)
		call("GET", strings.Replace(frame, "v=", "v=e", 1), "", 404)
		call("GET", "e1/code", "", 404)
		for name, value := range map[string]string{"Sec-Fetch-Dest": "document", "Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate"} {
			w, q := httptest.NewRecorder(), httptest.NewRequest("GET", "/api/cards/"+frame, nil)
			q.Header.Set(name, value)
			r.ServeHTTP(w, q)
			if want := map[bool]int{true: 200, false: 404}[name == "Sec-Fetch-Mode"]; w.Code != want || want == 200 && w.Header().Get("Content-Security-Policy") != "sandbox allow-scripts; frame-ancestors 'self'" {
				t.Error(name, w.Code, w.Header())
			}
		}
		call("PUT", "e1?as=ann", `{"version":2,`+good+`}`, 403)
		var list []struct{ Version int64 }
		call("PUT", "e1?as=shop", `{"version":2,`+good+`}`, 200)
		if err := json.Unmarshal([]byte(call("GET", "e1/versions?as=ann", "", 200)), &list); err != nil || len(list) != 2 || list[0].Version != 3 {
			t.Error(list, err)
		}
		call("GET", "e1/versions/2?as=ann", "", 200)
		call("GET", "e1/versions/1?as=ann", "", 404)
		call("GET", "e1/versions/2", "", 404)
		if saved != 3 {
			t.Error("OnSave: ", saved)
		}
		// The shelf: a template and a part of the designer.
		part := `{"kind":"picture","name":"Rose","group":"Flowers","url":"/api/files/ROSE","level":"premium"}`
		call("POST", "e1/shelf?as=ann", part, 404)
		call("POST", "e1/shelf?as=shop", `{"kind":"picture","name":"x","url":"https://evil.example.com/a"}`, 400)
		call("POST", "e1/shelf?as=shop", `{"kind":"template","name":"x","level":"vip"}`, 400)
		call("POST", "e1/shelf?as=shop", part, 200)
		var item Item
		if err := json.Unmarshal([]byte(call("POST", "e1/shelf?as=shop", `{"kind":"template","name":"Garden"}`, 200)), &item); err != nil || item.Level != Off {
			t.Fatal(item, err)
		}
		if text := call("GET", "e1/shelf?as=ann", "", 200); text != "[]" {
			t.Error("a normal user sees: ", text)
		}
		if text := call("GET", "e1/shelf?as=vip", "", 200); !strings.Contains(text, "Rose") || strings.Contains(text, "Garden") {
			t.Error("a premium user sees: ", text)
		}
		call("POST", "e1/use/"+item.ID+"?as=vip", "", 404)
		call("PUT", "e1/shelf/"+item.ID+"?as=vip", `{"name":"Garden","level":"free"}`, 404)
		call("PUT", "e1/shelf/"+item.ID+"?as=shop", `{"name":"Garden","level":"free"}`, 204)
		if text := call("POST", "e1/use/"+item.ID+"?as=ann", "", 200); !strings.Contains(text, `"version":4`) {
			t.Error(text)
		}
		if used, err := m.Uses(t.Context(), "/api/files/ROSE"); !used || err != nil {
			t.Error("the part is used", err)
		}
		call("DELETE", "e1/shelf/"+item.ID+"?as=ann", "", 404)
		call("DELETE", "e1/shelf/"+item.ID+"?as=shop", "", 204)
		call("DELETE", "e1/shelf/"+item.ID+"?as=shop", "", 404)
		text := call("PUT", "e1?as=shop", `{"version":4,"design":{"color":"#6e1836","color2":"#aa3300","look":"moving","song":{"url":"/api/files/SONG","name":"Our song"},"layers":[{"kind":"text","text":"Ann","w":50,"look":"shine"}],"pages":[{},{"look":"gold","layers":[{"kind":"picture","url":"/api/files/SECOND","w":50,"shape":"arch","look":"gold","aim":-20,"aim_y":0,"zoom":2.5}]}]}}`, 200)
		if !strings.Contains(text, `"look":"moving"`) || !strings.Contains(text, `"pages":[{"color":"#ffffff","layers":[]},{"color":"#ffffff","look":"gold"`) || !strings.Contains(text, `"shape":"arch"`) || !strings.Contains(text, `"aim_y":0,"zoom":2.5`) {
			t.Error("pages: ", text)
		}
		if used, err := m.Uses(t.Context(), "/api/files/SECOND"); !used || err != nil {
			t.Error("the photo on page 3 is used", err)
		}
		if used, err := m.Uses(t.Context(), "/api/files/SONG"); !used || err != nil {
			t.Error("the song is used", err)
		}
		if err := m.Delete(t.Context(), "e1"); err != nil {
			t.Error(err)
		}
		if _, err := m.Card(t.Context(), "e1"); !errors.Is(err, ErrNotFound) {
			t.Error(err)
		}
	})
}

func TestLinks(t *testing.T) {
	eachDatabase(t, func(t *testing.T, db *sql.DB, dialect string) {
		ctx, m := t.Context(), New(Config{DB: db, Dialect: dialect, Keep: 2})
		if err := m.Init(); err != nil {
			t.Fatal(err)
		}
		uses := func(file string, want bool) {
			t.Helper()
			if used, err := m.Uses(ctx, file); used != want || err != nil {
				t.Errorf("%s: %v, want %v, %v", file, used, want, err)
			}
		}
		// A card from before the links: found before and after the next start.
		if err := m.table.Insert(ctx, row{Key: "old 1", CardID: "old", Version: 1, Design: `{"song":{"url":"/api/files/OLD"}}`, Code: `<img src="/api/files/CODE?w=800">`}); err != nil {
			t.Fatal(err)
		}
		uses("/api/files/OLD", true)
		uses("/api/files/CODE", true)
		uses("/api/files/CODE?w=800", true)
		if err := m.Init(); err != nil {
			t.Fatal(err)
		}
		if left, err := m.table.Find(ctx, "WHERE linked = ?", false); err != nil || len(left) != 0 {
			t.Fatal(left, err)
		}
		uses("/api/files/OLD", true)
		uses("/api/files/CODE", true)
		uses("/api/files/COD", false)
		// Keep is 2: the first picture is free after the third version.
		card := Card{ID: "new", Code: `<img src="/api/files/ONE"><img src="/api/files/ONE">`}
		for _, code := range []string{"two", "three"} {
			var err error
			if card, err = m.Save(ctx, card); err != nil {
				t.Fatal(err)
			}
			uses("/api/files/ONE", true)
			card.Code = code
		}
		if _, err := m.Save(ctx, card); err != nil {
			t.Fatal(err)
		}
		uses("/api/files/ONE", false)
		if err := m.Delete(ctx, "old"); err != nil {
			t.Fatal(err)
		}
		uses("/api/files/OLD", false)
		if left, err := m.links.Find(ctx, ""); err != nil || len(left) != 0 {
			t.Error(left, err)
		}
	})
}
