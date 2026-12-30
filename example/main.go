// Demo of card-design-api: go run ./example, then open http://127.0.0.1:8127
package main

import (
	"context"
	"database/sql"
	_ "embed"
	"html/template"
	"log"
	"net/http"

	carddesignapi "github.com/SORNISITH/card-design-api"
	themeui "github.com/SORNISITH/theme-ui"
	"github.com/gin-gonic/gin"
	_ "modernc.org/sqlite"
)

//go:embed index.html
var pageText string

var page = template.Must(template.New("page").Parse(pageText))

// check [Private]: stops the demo on a setup error.
func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	db, err := sql.Open("sqlite", ":memory:")
	check(err)
	db.SetMaxOpenConns(1)
	r := gin.New()
	check(themeui.New(themeui.Config{Router: r, Pick: func(c *gin.Context) themeui.Theme {
		name, _ := c.Cookie("theme")
		theme, _ := themeui.Find(name)
		return theme
	}}).Init())
	r.GET("/", func(c *gin.Context) {
		if name, set := c.GetQuery("theme"); set {
			if theme, ok := themeui.Find(name); ok {
				c.SetCookie("theme", theme.Name, 0, "/", "", false, true)
			} else {
				c.SetCookie("theme", "", -1, "/", "", false, true)
			}
			c.Redirect(http.StatusSeeOther, "/")
			return
		}
		name, _ := c.Cookie("theme")
		theme, _ := themeui.Find(name)
		c.Header("Content-Type", "text/html; charset=utf-8")
		if err := page.Execute(c.Writer, gin.H{"Themes": themeui.Themes, "Theme": theme}); err != nil {
			log.Print(err)
		}
	})

	cards := carddesignapi.New(carddesignapi.Config{
		Router: r, DB: db, Dialect: "sqlite",
		Allow: func(*gin.Context, string) (carddesignapi.Access, bool) {
			return carddesignapi.Access{Designer: true, Values: map[string]string{"names": "Dara & Sophea", "guest": "Aunt Bopha"}, Back: "/"}, true
		},
	})
	check(cards.Init())
	_, err = cards.Save(context.Background(), carddesignapi.Card{
		ID: "demo",
		Design: carddesignapi.Design{
			Color: "#fdf8f0",
			Layers: []carddesignapi.Layer{
				{Kind: "text", Text: "Dear {guest}", X: 10, Y: 25, W: 80, Size: 6, Color: "#6e1836"},
				{Kind: "text", Text: "{names}", X: 10, Y: 45, W: 80, Size: 9, Color: "#222222"},
			},
		},
	})
	check(err)
	check(r.Run("127.0.0.1:8127"))
}
