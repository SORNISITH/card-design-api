package carddesignapi

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	Off     = "off"     // only designers see it
	Premium = "premium" // premium customers see it
	Free    = "free"    // everybody sees it
)

const maxItems = 2000

// Item [Public]: a part or a template that a designer has made for others.
type Item struct {
	ID        string `json:"id" db:"id,key,size=40"`
	Kind      string `json:"kind" db:"kind,size=20"` // "picture" | "video" | "template"
	Name      string `json:"name" db:"name,size=100"`
	Group     string `json:"group" db:"part_group,size=100"` // "Flowers"
	Level     string `json:"level" db:"level,size=20"`       // Off | Premium | Free
	URL       string `json:"url" db:"url,size=500"`          // the file; "" for a template
	CreatedAt int64  `json:"-" db:"created_at"`
}

// Shelf [Public]: returns the parts and templates that a visitor may use, sorted by group.
func (m *Module) Shelf(ctx context.Context, access Access) ([]Item, error) {
	items, err := m.shelf.Find(ctx, "ORDER BY part_group, created_at DESC, id")
	return slices.DeleteFunc(items, func(i Item) bool { return !access.sees(i) }), err
}

// sees [Private]: reports if a visitor may use an item.
func (a Access) sees(i Item) bool {
	return a.Designer || i.Level == Free || i.Level == Premium && a.Premium
}

// AddItem [Public]: puts a part on the shelf, or for a template a copy of the newest version of a card.
func (m *Module) AddItem(ctx context.Context, item Item, cardID string) (Item, error) {
	item.Level = cmp.Or(item.Level, Off)
	if err := m.checkItem(&item); err != nil {
		return item, err
	}
	if items, err := m.shelf.Find(ctx, ""); err != nil {
		return item, err
	} else if len(items) >= maxItems {
		return item, Problem("The shelf is full, delete old parts first.")
	}
	item.ID, item.CreatedAt = "shelf-"+strings.ToLower(rand.Text()), time.Now().UnixMilli()
	if item.Kind == "template" {
		card, err := m.Card(ctx, cardID)
		if err == nil {
			_, err = m.keep(ctx, Card{ID: item.ID, Design: card.Design, Code: card.Code})
		}
		if err != nil {
			return item, err
		}
	}
	return item, m.shelf.Insert(ctx, item)
}

// checkItem [Private]: cleans and checks an item.
func (m *Module) checkItem(item *Item) error {
	for _, text := range []*string{&item.Name, &item.Group} {
		*text = strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(*text, ""), "\x00", ""))
		if len([]rune(*text)) > 100 {
			return Problem("The name is too long, 100 letters at most.")
		}
	}
	switch {
	case item.Name == "":
		return Problem("Write a name.")
	case !slices.Contains([]string{Off, Premium, Free}, item.Level):
		return Problem("The level is off, premium or free.")
	case item.Kind == "template":
		item.URL = ""
	case item.Kind != "picture" && item.Kind != "video" || !m.own(item.URL):
		return Problem("Upload pictures and videos with the button.")
	}
	return nil
}

// ChangeItem [Public]: changes name, group and level; cards that use the item stay as they are.
func (m *Module) ChangeItem(ctx context.Context, item Item) error {
	old, err := m.item(ctx, item.ID)
	if err != nil {
		return err
	}
	item.Kind, item.URL = old.Kind, old.URL
	if err := m.checkItem(&item); err != nil {
		return err
	}
	_, err = m.shelf.Exec(ctx, "UPDATE {t} SET name = ?, part_group = ?, level = ? WHERE id = ?", item.Name, item.Group, item.Level, item.ID)
	return err
}

// RemoveItem [Public]: takes an item from the shelf; cards that use it stay as they are.
func (m *Module) RemoveItem(ctx context.Context, id string) error {
	if _, err := m.item(ctx, id); err != nil {
		return err
	}
	if _, err := m.shelf.Exec(ctx, "DELETE FROM {t} WHERE id = ?", id); err != nil {
		return err
	}
	return m.Delete(ctx, id)
}

// UseTemplate [Public]: saves a copy of a template as the newest version of a card.
func (m *Module) UseTemplate(ctx context.Context, id, cardID string) (Card, error) {
	item, err := m.item(ctx, id)
	if err == nil && item.Kind != "template" {
		err = ErrNotFound
	}
	var template, now Card
	if err == nil {
		template, err = m.Card(ctx, id)
	}
	if err == nil {
		if now, err = m.Card(ctx, cardID); errors.Is(err, ErrNotFound) {
			err = nil
		}
	}
	if err != nil {
		return Card{}, err
	}
	return m.Save(ctx, Card{ID: cardID, Version: now.Version, Design: template.Design, Code: template.Code})
}

// item [Private]: returns one item.
func (m *Module) item(ctx context.Context, id string) (Item, error) {
	items, err := m.shelf.Find(ctx, "WHERE id = ?", id)
	if err == nil && len(items) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return Item{}, err
	}
	return items[0], nil
}

// designer [Private]: answers 404 when the visitor may not fill the shelf.
func (m *Module) designer(c *gin.Context) bool {
	access, ok := m.allowed(c)
	if ok && !access.Designer {
		m.fail(c, ErrNotFound)
	}
	return ok && access.Designer
}

// handleShelf [Route]: GET /api/cards/:id/shelf
func (m *Module) handleShelf(c *gin.Context) {
	access, ok := m.allowed(c)
	if !ok {
		return
	}
	items, err := m.Shelf(c.Request.Context(), access)
	if err != nil {
		m.fail(c, err)
		return
	}
	// Templates come with their design, the editor shows them.
	rows, err := m.table.Find(c.Request.Context(), "WHERE card_id LIKE 'shelf-%'")
	if err != nil {
		m.fail(c, err)
		return
	}
	cards := map[string]gin.H{}
	for _, r := range rows {
		cards[r.CardID] = gin.H{"design": json.RawMessage(r.Design), "code": r.Code != ""}
	}
	type shown struct {
		Item
		Card gin.H `json:"card,omitempty"`
	}
	list := make([]shown, len(items))
	for i, item := range items {
		list[i] = shown{item, cards[item.ID]}
	}
	c.JSON(http.StatusOK, list)
}

// readItem [Private]: reads an item from the request.
func readItem(c *gin.Context) (item Item, ok bool) {
	if err := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 10000)).Decode(&item); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "The part cannot be read."})
		return item, false
	}
	return item, true
}

// handleAdd [Route]: POST /api/cards/:id/shelf
func (m *Module) handleAdd(c *gin.Context) {
	if !m.designer(c) {
		return
	}
	item, ok := readItem(c)
	if !ok {
		return
	}
	item, err := m.AddItem(c.Request.Context(), item, c.Param("id"))
	if err != nil {
		m.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, item)
}

// handleChange [Route]: PUT /api/cards/:id/shelf/:item
func (m *Module) handleChange(c *gin.Context) {
	if !m.designer(c) {
		return
	}
	item, ok := readItem(c)
	if !ok {
		return
	}
	item.ID = c.Param("item")
	if err := m.ChangeItem(c.Request.Context(), item); err != nil {
		m.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// handleRemove [Route]: DELETE /api/cards/:id/shelf/:item
func (m *Module) handleRemove(c *gin.Context) {
	if !m.designer(c) {
		return
	}
	if err := m.RemoveItem(c.Request.Context(), c.Param("item")); err != nil {
		m.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// handleUse [Route]: POST /api/cards/:id/use/:item
func (m *Module) handleUse(c *gin.Context) {
	access, ok := m.allowed(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	item, err := m.item(ctx, c.Param("item"))
	if err == nil && !access.sees(item) {
		err = ErrNotFound
	}
	var card Card
	if err == nil {
		card, err = m.UseTemplate(ctx, item.ID, c.Param("id"))
	}
	if err != nil {
		m.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, card)
}
