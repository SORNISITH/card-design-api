# card-design-api: Cards that people design by themselves

**[Example](https://sornisith.github.io/example/card-design-api)**

Saves cards made of texts, pictures, SVG and videos on one or more pages, with earlier versions. Designers put parts and templates on a shelf for normal or premium users. Every card fills in names and dates by itself. Works with SQLite, PostgreSQL and MySQL.

## Configuration

```go
cards := carddesignapi.New(carddesignapi.Config{
	Router: r, DB: db.DB, Dialect: string(db.Dialect), UI: carddesignui.New(carddesignui.Config{}),
	Allow: func(c *gin.Context, id string) (carddesignapi.Access, bool) {
		user, ok := auth.CurrentUser(c)
		return carddesignapi.Access{
			Designer: perms.Can(user.ID, "cards", "manage"), Premium: hasPaid(user.ID),
			Values: map[string]string{"names": "Dara & Sophea", "guest": "Aunt Bopha"}, Back: "/events",
		}, ok && ownsCard(user.ID, id)
	},
})
err := cards.Init()

html, err := cards.Show(ctx, eventID, map[string]string{"names": "Dara & Sophea", "guest": guest.Name}) // template.HTML
```

### Config

| Field | Type | Default |
| --- | --- | --- |
| `DB` | `*sql.DB` | required |
| `Router` | `gin.IRouter` | none = no routes |
| `Allow` | `func(c, id string) (Access, bool)` | required with `Router`; `false` = `404` |
| `Dialect` | `string` | `"sqlite"`, `"postgres"`, `"mysql"` |
| `Table` | `string` | `"nz_cards"`, and `"nz_cards_shelf"` |
| `Prefix` | `string` | `"/api/cards"` |
| `Files` | `string` | `"/api/files"`: address of `file-api`, other pictures are refused |
| `Start` | `Design` | empty white card |
| `Keep` | `int` | `20` versions of one card |
| `OnSave` | `func(ctx, card Card)` | none |
| `UI` | `Frontend` | none; `carddesignui.New(carddesignui.Config{})` |
| `Logger` | `*slog.Logger` | `slog.Default()` |

| Access | Meaning |
| --- | --- |
| `Designer` | writes own code, fills the shelf, sees all of it |
| `Premium` | sees `premium` and `free` items; others see `free` |
| `Values` | texts for `{names}` in the editor |
| `Back` | address of the Back button |

## Custom

```go
carddesignapi.Config{Start: carddesignapi.Design{Color: "#6e1836", Layers: []carddesignapi.Layer{
	{Kind: "text", Text: "{names}", X: 6, Y: 35, W: 88, Size: 11, Font: "serif", Color: "#e6b985", Motion: "rise"},
}}}

fileapi.Config{MaxSize: 20 << 20, Types: []string{"image/jpeg", "image/png", "image/gif", "image/webp", "image/svg+xml", "video/mp4", "video/webm", "audio/mpeg"}}

// before a file is deleted
used, err := cards.Uses(ctx, "/api/files/ID")
```

```go
carddesignapi.Design{
	Color: "#6e1836", Color2: "#d98b5f", Look: "moving",
	Layers: []carddesignapi.Layer{{Kind: "text", Text: "{names}", X: 6, Y: 35, W: 88, Size: 11, Look: "shine"}},
	Pages: []carddesignapi.Page{{Look: "gold", Layers: []carddesignapi.Layer{
		{Kind: "picture", URL: "/api/files/ID", X: 22, Y: 22, W: 56, Shape: "arch", Look: "gold"},
	}}},
}
```

| Field | Values |
| --- | --- |
| `Design.Look` `Page.Look` | `""` one color, `"fade"`, `"glow"`, `"moving"`: from `Color` to `Color2`; `"gold"` |
| `Layer.Look` | `""`, `"gold"`, `"shine"` = moving gold: letters, or the rim of a photo |
| `Layer.Shape` | `""`, `"soft"`, `"circle"`, `"arch"`, `"leaf"`, `"heart"`, `"diamond"` |
| `Layer.Aim` `Layer.AimY` `Layer.Zoom` | `-50` to `50`, `1` to `5`: part of the photo in the frame |
| `Layer.Loud` | `true`: video with its own sound |
| `Design.Song` | `&carddesignapi.Song{URL: "/api/files/ID", Name: "Our song"}`: repeats; browsers start it after a tap |
| `Layer.Motion` | `""`, `"fade"`, `"rise"`, `"grow"`, `"sway"`, `"float"`, `"spin"`, `"beat"` |

Own code of a designer, `{{names}}` is filled in:

```html
<style>@keyframes in { from { opacity: 0 } } h1 { animation: in 2s }</style>
<h1>{{names}}</h1><p>{{guest}}</p>
<script>addEventListener('message', e => { if (e.data === 'open') start() })</script>
```

## API

- `carddesignapi.New(config Config) *Module`, `(m *Module) Init() error`
- `Show(ctx, id, values) (template.HTML, error)`
- `Card(ctx, id) (Card, error)`, `Save(ctx, Card) (Card, error)`: `ErrOld` when somebody saved a newer version
- `Delete(ctx, id) error`, `Uses(ctx, link) (bool, error)`
- `Shelf(ctx, Access) ([]Item, error)`, `AddItem(ctx, Item, cardID) (Item, error)`, `ChangeItem(ctx, Item) error`, `RemoveItem(ctx, id) error`, `UseTemplate(ctx, id, cardID) (Card, error)`

## Endpoints

| Method | Path | Returns |
| --- | --- | --- |
| `GET` `PUT` | `/api/cards/:id` | card, values; saves a new version, `409` when it is older |
| `GET` | `/api/cards/:id/code` | own code, only inside the frame that `Show` makes |
| `GET` | `/api/cards/:id/versions` `/versions/:version` | earlier versions |
| `GET` | `/api/cards/:id/shelf` | parts and templates for this user |
| `POST` | `/api/cards/:id/shelf` `{"kind": "picture", "name": "Rose", "group": "Flowers", "level": "free", "url": "/api/files/ID"}` | new part; `"kind": "template"` copies this card; designers only |
| `PUT` `DELETE` | `/api/cards/:id/shelf/:item` | name, group, level `off` `premium` `free`; designers only |
| `POST` | `/api/cards/:id/use/:item` | copies a template into this card |

## Security

- SVG: `file-api` refuses scripts, events and links; cards show it with `<img>`, where nothing can run.
- Own code runs in `<iframe sandbox="allow-scripts">`: it cannot read the page, cookies or other guests. Only designers can save it.
- Texts are never HTML. Colors, fonts, motions and addresses are checked on the server.

## Limits

- 10 pages, 60 pieces on a page, 2000 items on the shelf, 300 KB of own code.
- Premium parts are hidden from other users, but a person who knows the address of a file can use it.
- A template keeps the pictures of its card: take out photos of customers first.
