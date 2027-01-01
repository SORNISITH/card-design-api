// Package carddesignapi:
//
//	cards := carddesignapi.New(carddesignapi.Config{Router: r, DB: db.DB, Allow: allow, UI: carddesignui.New(carddesignui.Config{})})
//	err := cards.Init()
//	html, err := cards.Show(ctx, eventID, map[string]string{"names": "Dara & Sophea", "guest": "Aunt Bopha"})
//
// Routes: GET PUT /api/cards/:id  GET /api/cards/:id/versions[/:version]  GET POST PUT DELETE /api/cards/:id/shelf[/:item]
// Custom: Config{Prefix: "/cards", Start: design, Keep: 50, OnSave: fn}
package carddesignapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	dbtable "github.com/SORNISITH/db-table"
	"github.com/gin-gonic/gin"
)

const (
	maxLayers = 60 // pieces of one page
	maxPages  = 10
	maxText   = 2000   // letters of one layer
	maxCode   = 300000 // bytes
)

// ErrNotFound [Public]: there is no card with this id or version.
var ErrNotFound = errors.New("card-design-api: card not found")

// ErrOld [Public]: somebody saved a newer version.
var ErrOld = errors.New("card-design-api: the card was changed in another window")

// Problem [Public]: a wrong value in a design.
type Problem string

// Error [Public]: returns the message.
func (p Problem) Error() string { return string(p) }

// Layer [Public]: one piece on the card, sizes in percent of the card.
type Layer struct {
	Kind   string  `json:"kind"`            // "text" | "picture" | "video"
	Text   string  `json:"text,omitempty"`  // "Dear {guest}"
	URL    string  `json:"url,omitempty"`   // "/api/files/ID"
	Fill   bool    `json:"fill,omitempty"`  // covers the whole screen
	X      float64 `json:"x"`               // left side, -100 to 100
	Y      float64 `json:"y"`               // top, -100 to 100
	W      float64 `json:"w"`               // width, 1 to 200
	Turn   float64 `json:"turn,omitempty"`  // degrees
	Size   float64 `json:"size,omitempty"`  // letters, percent of the card width
	Font   string  `json:"font,omitempty"`  // name of a font of the page
	Color  string  `json:"color,omitempty"` // "#6e1836"
	Align  string  `json:"align,omitempty"` // "center" (default) | "left" | "right"
	Clear  float64 `json:"clear,omitempty"` // 0 (default) to 95, 50 is half transparent
	Motion string  `json:"motion,omitempty"`
	Delay  float64 `json:"delay,omitempty"` // seconds
	Look   string  `json:"look,omitempty"`  // "" | "gold" | "shine" (moving gold): letters, or the rim of a photo
	Shape  string  `json:"shape,omitempty"` // photo frame: "" | "soft" | "circle" | "arch" | "leaf" | "heart" | "diamond"
	Aim    float64 `json:"aim,omitempty"`   // part of the photo in the frame, -50 to 50

	AimY *float64 `json:"aim_y,omitempty"` // up and down, nil = Aim
	Zoom float64  `json:"zoom,omitempty"`  // size of the photo in the frame, 1 to 5, 0 = 1

	Loud bool `json:"loud,omitempty"` // video with its own sound
}

// Page [Public]: one screen of a card.
type Page struct {
	Color  string  `json:"color"`
	Color2 string  `json:"color2,omitempty"` // second color of "fade", "glow" and "moving"
	Look   string  `json:"look,omitempty"`   // "" | "fade" | "glow" | "moving" | "gold"
	Layers []Layer `json:"layers"`
}

// Design [Public]: a card made of layers, the first one is at the back; guests scroll down to Pages.
type Design struct {
	Color  string  `json:"color"`
	Color2 string  `json:"color2,omitempty"`
	Look   string  `json:"look,omitempty"`
	Layers []Layer `json:"layers"`
	Pages  []Page  `json:"pages,omitempty"` // the second page and the ones after it
	Song   *Song   `json:"song,omitempty"`
}

// Song [Public]: music of a card, it repeats.
type Song struct {
	URL  string `json:"url"`
	Name string `json:"name,omitempty"`
}

// Card [Public]: one version of a card; Code is shown instead of the design.
type Card struct {
	ID      string    `json:"id"`
	Version int64     `json:"version"`
	Design  Design    `json:"design"`
	Code    string    `json:"code"`
	SavedAt time.Time `json:"saved_at"`
}

// Access [Public]: what a visitor may do with a card.
type Access struct {
	Designer bool              // may write HTML, CSS and JavaScript and fill the shelf: only for people you trust
	Premium  bool              // sees the premium parts and templates of the shelf
	Values   map[string]string // {"names": "Dara & Sophea", "guest": "Aunt Bopha"}, shown in the editor
	Back     string            // "/events/ID/guests", address of the button to leave the editor
}

// Frontend [Interface]: mounts the editor and the script that shows a card.
type Frontend interface {
	Mount(router gin.IRouter, api, files string) error
	Script() string // address of the script with <nz-card>
	Assets() string // "/cards/art/", pictures of the editor that a design can use
}

// Config [Public]: settings and dependencies.
type Config struct {
	DB      *sql.DB                                        // required
	Dialect string                                         // "sqlite" (default) | "postgres" | "mysql"
	Table   string                                         // "nz_cards" (default)
	Router  gin.IRouter                                    // nil -> no routes
	Allow   func(c *gin.Context, id string) (Access, bool) // required with Router, tells who may edit a card
	Prefix  string                                         // "/api/cards" (default)
	Files   string                                         // "/api/files" (default), address of file-api; other pictures are refused
	Start   Design                                         // design of a card that is not saved yet
	Keep    int                                            // 20 (default), versions of one card
	OnSave  func(ctx context.Context, card Card)           // runs after every save
	UI      Frontend                                       // carddesignui.New(carddesignui.Config{})
	Logger  *slog.Logger                                   // slog.Default() (default)
}

// row [Private]: one version in the database.
type row struct {
	Key       string `db:"id,key,size=80"` // "CARD 7": two people cannot save the same version
	CardID    string `db:"card_id,size=60,index"`
	Version   int64  `db:"version"`
	Design    string `db:"design"`
	Code      string `db:"code"`
	CreatedAt int64  `db:"created_at"`
	Linked    bool   `db:"linked,index"` // false: its files are not in the table of links yet
}

// link [Private]: a file in one version of a card.
type link struct {
	ID      string `db:"id,key,size=64"` // hash of the version and the file
	CardID  string `db:"card_id,size=60,index"`
	Version int64  `db:"version"`
	File    string `db:"file,size=191,index"` // the part after Config.Files
}

// Module [Public]: saves and shows cards.
type Module struct {
	config Config
	base   string // of the router group
	table  dbtable.Table[row]
	shelf  dbtable.Table[Item]
	links  dbtable.Table[link]
	file   *regexp.Regexp // the address of a file in a design or in code
}

var (
	cardID    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,60}$`)
	colorText = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	fontText  = regexp.MustCompile(`^[A-Za-z0-9 -]{0,40}$`)
	linkText  = regexp.MustCompile(`^[A-Za-z0-9._-]+(\?[a-z]=[A-Za-z0-9]+)?$`)
	motions   = []string{"", "fade", "rise", "grow", "sway", "float", "spin", "beat"}
	aligns    = []string{"", "center", "left", "right"}
	looks     = []string{"", "gold", "shine"}
	shapes    = []string{"", "soft", "circle", "arch", "leaf", "heart", "diamond"}
	grounds   = []string{"", "fade", "glow", "moving", "gold"}
)

// New [Public]: creates the module.
func New(config Config) *Module {
	or := func(value *string, fallback string) {
		if *value == "" {
			*value = fallback
		}
	}
	or(&config.Dialect, "sqlite")
	or(&config.Table, "nz_cards")
	or(&config.Prefix, "/api/cards")
	or(&config.Files, "/api/files")
	or(&config.Start.Color, "#ffffff")
	if config.Keep <= 0 {
		config.Keep = 20
	}
	if config.Logger == nil {
		config.Logger = slog.Default()
	}
	return &Module{config: config, table: dbtable.Table[row]{DB: config.DB, Dialect: config.Dialect, Name: config.Table}, shelf: dbtable.Table[Item]{DB: config.DB, Dialect: config.Dialect, Name: config.Table + "_shelf"},
		links: dbtable.Table[link]{DB: config.DB, Dialect: config.Dialect, Name: config.Table + "_links"}, file: regexp.MustCompile(regexp.QuoteMeta(config.Files) + `/([A-Za-z0-9_-]{1,191})`)}
}

// Init [Public]: creates the table and mounts the routes.
func (m *Module) Init() error {
	c := m.config
	if c.DB == nil {
		return errors.New("card-design-api: DB is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := errors.Join(m.table.Sync(ctx), m.shelf.Sync(ctx), m.links.Sync(ctx)); err != nil {
		return err
	}
	m.linkOld(ctx)
	if c.Router == nil {
		return nil
	}
	if c.Allow == nil {
		return errors.New("card-design-api: Allow is required")
	}
	if group, ok := c.Router.(interface{ BasePath() string }); ok {
		m.base = strings.TrimRight(group.BasePath(), "/")
	}
	c.Router.GET(c.Prefix+"/:id", m.handleGet)
	c.Router.PUT(c.Prefix+"/:id", m.handleSave)
	c.Router.GET(c.Prefix+"/:id/code", m.handleCode)
	c.Router.GET(c.Prefix+"/:id/versions", m.handleVersions)
	c.Router.GET(c.Prefix+"/:id/versions/:version", m.handleVersion)
	c.Router.GET(c.Prefix+"/:id/shelf", m.handleShelf)
	c.Router.POST(c.Prefix+"/:id/shelf", m.handleAdd)
	c.Router.PUT(c.Prefix+"/:id/shelf/:item", m.handleChange)
	c.Router.DELETE(c.Prefix+"/:id/shelf/:item", m.handleRemove)
	c.Router.POST(c.Prefix+"/:id/use/:item", m.handleUse)
	if c.UI != nil {
		return c.UI.Mount(c.Router, c.Prefix, c.Files)
	}
	return nil
}

// Card [Public]: returns the newest version.
func (m *Module) Card(ctx context.Context, id string) (Card, error) {
	return m.one(ctx, "WHERE card_id = ? ORDER BY version DESC LIMIT 1", id)
}

// one [Private]: returns the first card of a query.
func (m *Module) one(ctx context.Context, where string, args ...any) (Card, error) {
	rows, err := m.table.Find(ctx, where, args...)
	if err != nil {
		return Card{}, err
	}
	if len(rows) == 0 {
		return Card{}, ErrNotFound
	}
	card := Card{ID: rows[0].CardID, Version: rows[0].Version, Code: rows[0].Code, SavedAt: time.UnixMilli(rows[0].CreatedAt)}
	return card, json.Unmarshal([]byte(rows[0].Design), &card.Design)
}

// Save [Public]: saves a new version; card.Version is the version that was changed, 0 for a new card.
func (m *Module) Save(ctx context.Context, card Card) (Card, error) {
	card, err := m.keep(ctx, card)
	if err == nil && m.config.OnSave != nil {
		m.config.OnSave(ctx, card)
	}
	return card, err
}

// keep [Private]: checks a card and writes the new version.
func (m *Module) keep(ctx context.Context, card Card) (Card, error) {
	if !cardID.MatchString(card.ID) {
		return card, Problem("Wrong id.")
	}
	if err := m.check(&card); err != nil {
		return card, err
	}
	design, err := json.Marshal(card.Design)
	if err != nil {
		return card, err
	}
	now, err := m.Card(ctx, card.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return card, err
	}
	if now.Version != card.Version {
		return card, ErrOld
	}
	card.Version++
	card.SavedAt = time.Now()
	saved := row{Key: card.ID + " " + strconv.FormatInt(card.Version, 10), CardID: card.ID, Version: card.Version, Design: string(design), Code: card.Code, CreatedAt: card.SavedAt.UnixMilli()}
	if err = m.table.Insert(ctx, saved); err != nil {
		if now, again := m.Card(ctx, card.ID); again == nil && now.Version >= card.Version {
			return card, ErrOld
		}
		return card, err
	}
	if err := m.saveLinks(ctx, saved); err != nil { // Uses reads the card itself until this works
		m.config.Logger.Error("card-design-api: save links", "error", err)
	}
	if err := m.drop(ctx, card.ID, card.Version-int64(m.config.Keep)); err != nil {
		m.config.Logger.Error("card-design-api: delete old versions", "error", err)
	}
	return card, nil
}

// Delete [Public]: deletes a card with all versions.
func (m *Module) Delete(ctx context.Context, id string) error {
	return m.drop(ctx, id, math.MaxInt64)
}

// drop [Private]: deletes the versions of a card up to this one; links go last, so a used file never looks free.
func (m *Module) drop(ctx context.Context, id string, version int64) error {
	_, err := m.table.Exec(ctx, "DELETE FROM {t} WHERE card_id = ? AND version <= ?", id, version)
	if err == nil {
		_, err = m.links.Exec(ctx, "DELETE FROM {t} WHERE card_id = ? AND version <= ?", id, version)
	}
	return err
}

// saveLinks [Private]: saves the files of a version, then marks the version.
func (m *Module) saveLinks(ctx context.Context, r row) error {
	if _, err := m.links.Exec(ctx, "DELETE FROM {t} WHERE card_id = ? AND version = ?", r.CardID, r.Version); err != nil {
		return err
	}
	files := map[string]bool{}
	for _, found := range m.file.FindAllStringSubmatch(r.Design+"\n"+r.Code, -1) {
		files[found[1]] = true
	}
	for file := range files {
		if err := m.links.Insert(ctx, link{fmt.Sprintf("%x", sha256.Sum256([]byte(r.Key+"\x00"+file))), r.CardID, r.Version, file}); err != nil {
			return err
		}
	}
	_, err := m.table.Exec(ctx, "UPDATE {t} SET linked = ? WHERE id = ?", true, r.Key)
	return err
}

// linkOld [Private]: saves the links of cards from before the table of links; what does not fit in the time of Init comes at the next start.
func (m *Module) linkOld(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for {
		rows, err := m.table.Find(ctx, "WHERE linked = ? LIMIT 100", false)
		for _, r := range rows {
			if err == nil {
				err = m.saveLinks(ctx, r)
			}
		}
		if err != nil {
			m.config.Logger.Warn("card-design-api: links of old cards, goes on at the next start", "error", err)
		}
		if err != nil || len(rows) == 0 {
			return
		}
	}
}

// Uses [Public]: reports if the shelf or any version of any card has this file: "/api/files/ID".
func (m *Module) Uses(ctx context.Context, link string) (bool, error) {
	where, args := "", []any{}
	if found := m.file.FindStringSubmatch(link); found != nil && found[0] == link {
		links, err := m.links.Find(ctx, "WHERE file = ? LIMIT 1", found[1])
		if err != nil || len(links) > 0 {
			return len(links) > 0, err
		}
		where, args = "linked = ? AND ", []any{false}
	}
	like := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(link) + "%"
	rows, err := m.table.Find(ctx, "WHERE "+where+"(design LIKE ? ESCAPE '!' OR code LIKE ? ESCAPE '!') LIMIT 1", append(args, like, like)...)
	if err != nil || len(rows) > 0 {
		return len(rows) > 0, err
	}
	items, err := m.shelf.Find(ctx, "WHERE url LIKE ? ESCAPE '!' LIMIT 1", like)
	return len(items) > 0, err
}

// check [Private]: cleans and checks a card.
func (m *Module) check(card *Card) error {
	if len(card.Code) > maxCode {
		return Problem("The code is too long, 300 KB at most.")
	}
	card.Code = strings.ReplaceAll(strings.ToValidUTF8(card.Code, ""), "\x00", "")
	d := &card.Design
	if len(d.Pages) >= maxPages {
		return Problem(fmt.Sprintf("%d pages at most.", maxPages))
	}
	if d.Song != nil && (!m.own(d.Song.URL) || len(d.Song.Name) > 300) {
		return Problem("Upload the music with the button.")
	}
	first := Page{d.Color, d.Color2, d.Look, d.Layers}
	if err := m.checkPage(&first); err != nil {
		return err
	}
	d.Color, d.Color2, d.Look, d.Layers = first.Color, first.Color2, first.Look, first.Layers
	for i := range d.Pages {
		if err := m.checkPage(&d.Pages[i]); err != nil {
			return Problem(fmt.Sprintf("Page %d: %s", i+2, err))
		}
	}
	return nil
}

// checkPage [Private]: cleans and checks one page.
func (m *Module) checkPage(d *Page) error {
	if d.Layers == nil {
		d.Layers = []Layer{}
	}
	if d.Color == "" {
		d.Color = "#ffffff"
	}
	if !colorText.MatchString(d.Color) || d.Color2 != "" && !colorText.MatchString(d.Color2) || !slices.Contains(grounds, d.Look) || len(d.Layers) > maxLayers {
		return Problem(fmt.Sprintf("The color is like #aa3300, and %d pieces at most.", maxLayers))
	}
	for i := range d.Layers {
		l := &d.Layers[i]
		l.Text = strings.ReplaceAll(strings.ToValidUTF8(l.Text, ""), "\x00", "")
		in := func(value, from, to float64) bool { return value >= from && value <= to } // false for NaN
		if !in(l.X, -100, 100) || !in(l.Y, -100, 100) || !in(l.W, 1, 200) || !in(l.Turn, -360, 360) || !in(l.Size, 0, 60) || !in(l.Clear, 0, 95) || !in(l.Delay, 0, 30) || !in(l.Aim, -50, 50) || l.AimY != nil && !in(*l.AimY, -50, 50) || l.Zoom != 0 && !in(l.Zoom, 1, 5) {
			return Problem(fmt.Sprintf("Piece %d is too big or too far away.", i+1))
		}
		if l.Color != "" && !colorText.MatchString(l.Color) || !fontText.MatchString(l.Font) || !slices.Contains(motions, l.Motion) || !slices.Contains(aligns, l.Align) || !slices.Contains(looks, l.Look) || !slices.Contains(shapes, l.Shape) {
			return Problem(fmt.Sprintf("Piece %d has a wrong color, font or motion.", i+1))
		}
		switch l.Kind {
		case "text":
			if len([]rune(l.Text)) > maxText {
				return Problem(fmt.Sprintf("Text %d is too long, %d letters at most.", i+1, maxText))
			}
			l.URL, l.Fill, l.Shape = "", false, ""
		case "picture", "video":
			// Only own files: a picture from another website could follow the guests.
			if !m.own(l.URL) {
				return Problem("Upload pictures and videos with the button.")
			}
			l.Text = ""
		default:
			return Problem("Unknown piece: " + l.Kind)
		}
	}
	return nil
}

// own [Private]: reports if a file is from file-api or from the editor.
func (m *Module) own(link string) bool {
	name, ok := strings.CutPrefix(link, m.config.Files+"/")
	if !ok && m.config.UI != nil && m.config.UI.Assets() != "" {
		name, ok = strings.CutPrefix(link, m.config.UI.Assets())
	}
	return ok && linkText.MatchString(name)
}

// Show [Public]: returns the HTML of a card for guests; {names} in a text and {{names}} in code become values["names"].
func (m *Module) Show(ctx context.Context, id string, values map[string]string) (template.HTML, error) {
	card, err := m.Card(ctx, id)
	if errors.Is(err, ErrNotFound) && len(m.config.Start.Layers) > 0 {
		card, err = Card{Design: m.config.Start}, nil
	}
	if err != nil {
		return "", err
	}
	if card.Code != "" {
		return template.HTML(m.frame(card, values)), nil
	}
	// json.Marshal writes < as \u003c, so a text cannot end the script.
	data, err := json.Marshal(gin.H{"design": card.Design, "values": values})
	if err != nil {
		return "", err
	}
	page := `<nz-card><script type="application/json">` + string(data) + `</script></nz-card>`
	if m.config.UI != nil {
		page += `<script type="module" src="` + html.EscapeString(m.config.UI.Script()) + `"></script>`
	}
	return template.HTML(page), nil
}

// frame [Private]: puts code into a closed frame: it cannot read the page, the cookies or the guest list.
func (m *Module) frame(card Card, values map[string]string) string {
	source := `srcdoc="` + html.EscapeString(fill(card.Code, values)) + `"`
	if m.config.Router != nil {
		// Its own address: a frame with srcdoc gets the rules for scripts from the page around it.
		data, _ := json.Marshal(values) // texts only, never fails
		sent := base64.RawURLEncoding.EncodeToString(data)
		source = `src="` + html.EscapeString(m.base+m.config.Prefix+"/"+url.PathEscape(card.ID)+"/code?v="+sent+"&k="+codeKey(card.Code, sent)) + `"`
	}
	return `<iframe class="nz-code" sandbox="allow-scripts" allow="autoplay" title="` + html.EscapeString(values["names"]) + `" ` + source + `></iframe>`
}

// fill [Private]: puts the values into the code, as text.
func fill(code string, values map[string]string) string {
	pairs := make([]string, 0, 2*len(values))
	for name, value := range values {
		pairs = append(pairs, "{{"+name+"}}", html.EscapeString(value))
	}
	return strings.NewReplacer(pairs...).Replace(code)
}

// codeKey [Private]: only who has seen the card knows it.
func codeKey(code, sent string) string {
	sum := sha256.Sum256([]byte(code + "\x00" + sent))
	return hex.EncodeToString(sum[:16])
}

// handleCode [Route]: GET /api/cards/:id/code, the own code of a card, only inside the frame of Show
func (m *Module) handleCode(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	card, err := m.Card(c.Request.Context(), c.Param("id"))
	if err != nil && !errors.Is(err, ErrNotFound) {
		_ = c.Error(err)
		c.Status(http.StatusInternalServerError)
		return
	}
	var values map[string]string
	data, wrong := base64.RawURLEncoding.DecodeString(c.Query("v"))
	from, into := c.GetHeader("Sec-Fetch-Site"), c.GetHeader("Sec-Fetch-Dest")
	if err != nil || card.Code == "" || c.Query("k") != codeKey(card.Code, c.Query("v")) || wrong != nil || json.Unmarshal(data, &values) != nil || from != "" && from != "same-origin" || into != "" && into != "iframe" {
		c.Status(http.StatusNotFound)
		return
	}
	c.Header("Content-Security-Policy", "sandbox allow-scripts; frame-ancestors 'self'")
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(fill(card.Code, values)))
}
