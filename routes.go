package carddesignapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
)

// allowed [Private]: asks the app, answers 404 when the visitor may not edit the card.
func (m *Module) allowed(c *gin.Context) (Access, bool) {
	access, ok := m.config.Allow(c, c.Param("id"))
	if !ok || !cardID.MatchString(c.Param("id")) {
		if !c.Writer.Written() {
			c.JSON(http.StatusNotFound, gin.H{"error": "card not found"})
		}
		return access, false
	}
	c.Header("Cache-Control", "no-store")
	return access, true
}

// fail [Private]: answers with the right status for an error.
func (m *Module) fail(c *gin.Context, err error) {
	var problem Problem
	switch {
	case errors.As(err, &problem):
		c.JSON(http.StatusBadRequest, gin.H{"error": problem.Error()})
	case errors.Is(err, ErrOld):
		c.JSON(http.StatusConflict, gin.H{"error": "The card was changed in another window. Open it again."})
	case errors.Is(err, ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "card not found"})
	default:
		m.config.Logger.Error("card-design-api", "path", c.FullPath(), "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Something went wrong, try again."})
	}
}

// handleGet [Route]: GET /api/cards/:id
func (m *Module) handleGet(c *gin.Context) {
	access, ok := m.allowed(c)
	if !ok {
		return
	}
	card, err := m.Card(c.Request.Context(), c.Param("id"))
	if errors.Is(err, ErrNotFound) {
		card, err = Card{ID: c.Param("id"), Design: m.config.Start}, nil
	}
	if err != nil {
		m.fail(c, err)
		return
	}
	if card.Design.Layers == nil {
		card.Design.Layers = []Layer{}
	}
	c.JSON(http.StatusOK, gin.H{"card": card, "values": access.Values, "back": access.Back, "designer": access.Designer})
}

// handleSave [Route]: PUT /api/cards/:id
func (m *Module) handleSave(c *gin.Context) {
	access, ok := m.allowed(c)
	if !ok {
		return
	}
	var in struct {
		Version int64  `json:"version"`
		Design  Design `json:"design"`
		Code    string `json:"code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)).Decode(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "The design cannot be read."})
		return
	}
	ctx, id := c.Request.Context(), c.Param("id")
	if !access.Designer {
		// Code of the designer stays, a customer can neither change nor remove it.
		now, err := m.Card(ctx, id)
		if err != nil && !errors.Is(err, ErrNotFound) {
			m.fail(c, err)
			return
		}
		if in.Code != now.Code {
			c.JSON(http.StatusForbidden, gin.H{"error": "Only the designer can change the code."})
			return
		}
	}
	card, err := m.Save(ctx, Card{ID: id, Version: in.Version, Design: in.Design, Code: in.Code})
	if err != nil {
		m.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, card)
}

// handleVersions [Route]: GET /api/cards/:id/versions
func (m *Module) handleVersions(c *gin.Context) {
	if _, ok := m.allowed(c); !ok {
		return
	}
	rows, err := m.table.Find(c.Request.Context(), "WHERE card_id = ? ORDER BY version DESC", c.Param("id"))
	if err != nil {
		m.fail(c, err)
		return
	}
	list := make([]gin.H, len(rows))
	for i, r := range rows {
		list[i] = gin.H{"version": r.Version, "saved_at": r.CreatedAt}
	}
	c.JSON(http.StatusOK, list)
}

// handleVersion [Route]: GET /api/cards/:id/versions/:version
func (m *Module) handleVersion(c *gin.Context) {
	if _, ok := m.allowed(c); !ok {
		return
	}
	version, _ := strconv.ParseInt(c.Param("version"), 10, 64)
	card, err := m.one(c.Request.Context(), "WHERE card_id = ? AND version = ?", c.Param("id"), version)
	if err != nil {
		m.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, card)
}
