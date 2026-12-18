# A2UI reference — Data display

Catalog: `https://lobehub.com/a2ui/catalog/v1` (A2UI 1.0, `@lobehub/a2ui` 1.11.0). Generated from `buildA2uiDocs` / the catalog schema; `?` marks optional props in signatures. Return to SKILL.md via `plugins__skill(name: "a2ui:a2ui")`.

KPIs, tables, cards for people/places/products, maps, feedback and status. Arrays such as `items`, `rows`, `data`, `markers` and `places` may be literals or `{"@path": "/key"}` bound via `updateDataModel`. `format*` functions (see SKILL.md index) format numbers, currency and dates inside any dynamic prop.

## Components

### Stat

- Stat(label: string, value: string|number, delta?: string, trend?: "up"|"down"|"flat", polarity?: "higher-is-better"|"lower-is-better"|"neutral", caption?: string, tone?: "default"|"positive"|"negative"|"warning"|"info"|"accent", icon?: string) — One numeric KPI: label, short value (number or <10 chars like '$84k'), optional delta (e.g. '+4.2%'), caption.
- Required props (besides `component: "Stat"` and `id`): label, value

### StatGroup

- StatGroup(items: {label, value, delta?, trend?, polarity?, tone?, caption?}[]) — Compact strip of several KPIs in one card.
- Required props (besides `component: "StatGroup"` and `id`): items

### Sparkline

- Sparkline(label?: string, values: number[], value?: string, delta?: string, tone?: "positive"|"negative"|"default") — Tiny trend with label and latest value; a compact KPI with history, fits in a Grid instead of Stat. values: numbers.
- Required props (besides `component: "Sparkline"` and `id`): values

### DataTable

- DataTable(title?: string, columns: {key, label, format?, align?}[], rows: object[], searchable?: bool, pageSize?: number) — Sortable, filterable table (TanStack Table) whose "link" cells open a PR, branch, issue or other https page in a new tab.
- Required props (besides `component: "DataTable"` and `id`): columns, rows

### KeyValueList

- KeyValueList(title?: string, items: {label, value, hint?}[], columns?: number) — Label/value rows, e.g. specs or order details.
- Required props (besides `component: "KeyValueList"` and `id`): items

### Timeline

- Timeline(items: {title, time?, description?, status?, icon?}[]) — Vertical timeline of dated events or steps with status.
- Required props (besides `component: "Timeline"` and `id`): items

### Agenda

- Agenda(title?: string, days: {date, label?, events}[]) — Calendar agenda: days with timed events (conference, week plan, schedule).
- Required props (besides `component: "Agenda"` and `id`): days

### ComparisonTable

- ComparisonTable(title?: string, options: string[], rows: {feature, values}[], highlight?: number) — Feature matrix comparing options side by side. options are the option names as strings; rows [{feature, values}] with one value per optio...
- Required props (besides `component: "ComparisonTable"` and `id`): options, rows

### Progress

- Progress(label?: string, value: number, caption?: string, tone?: "accent"|"default"|"error"|"info"|"negative"|"positive"|"success"|"warning") — Labelled progress bar, value 0-100: goals, budgets used, completion, coverage.
- Required props (besides `component: "Progress"` and `id`): value

### RadialProgress

- RadialProgress(label?: string, value: number, display?: string, tone?: "default"|"positive"|"negative"|"warning"|"info"|"accent") — Ring with centered value, value 0-100: a single score or percent complete.
- Required props (besides `component: "RadialProgress"` and `id`): value

### Rating

- Rating(value: number, count?: number, label?: string) — Star rating (0-5) with optional review count: products, places, reviews.
- Required props (besides `component: "Rating"` and `id`): value

### Avatar

- Avatar(name?: string, image?: string, subtitle?: string, size?: "sm"|"md"|"lg"|number, status?: "online"|"away"|"offline") — Person avatar (initials if no image) with name and subtitle: authors, owners, reviewers.
- Required props (besides `component: "Avatar"` and `id`): (none beyond `component`)

### AvatarGroup

- AvatarGroup(people: {name, image?}[], max?: number, label?: string) — Overlapping avatar stack with +N overflow: attendees, team members, reviewers.
- Required props (besides `component: "AvatarGroup"` and `id`): people

### TagList

- TagList(tags: string[], tone?: "default"|"positive"|"negative"|"warning"|"info"|"accent") — Wrapping list of tags/chips.
- Required props (besides `component: "TagList"` and `id`): tags

### Badge

- Badge(label: string, variant?: "soft"|"solid"|"outline", color?: "secondary"|"success"|"danger"|"warning"|"info"|"discovery", size?: "sm"|"md"|"lg", pill?: bool, …) — A small status pill.
- A small status pill. Use the colors success, danger and warning only to show a status, not for decoration.
- Required props (besides `component: "Badge"` and `id`): label

### Alert

- Alert(title: string, message?: string, tone?: "info"|"success"|"warning"|"error") — Inline alert with icon, title and message.
- Required props (besides `component: "Alert"` and `id`): title

### Callout

- Callout(title?: string, text?: string, icon?: string, actionLabel?: string, onAction?: action) — Highlighted tip or note with optional emoji/icon and a call to action.
- Required props (besides `component: "Callout"` and `id`): (none beyond `component`)

### EmptyState

- EmptyState(title: string, description?: string, icon?: string, actionLabel?: string, onAction?: action) — Empty or zero-results state with icon, title, hint and optional action: no matches, nothing scheduled, inbox zero.
- Required props (besides `component: "EmptyState"` and `id`): title

### CodeBlock

- CodeBlock(code: string, language?: string, filename?: string) — Syntax-colored code with language label and copy button.
- Required props (besides `component: "CodeBlock"` and `id`): code

### Quote

- Quote(text: string, author?: string, …) — Pull quote with attribution: testimonial, review, reviewer comment.
- Required props (besides `component: "Quote"` and `id`): text

### Kbd

- Kbd(keys: string[], label?: string) — Keyboard shortcut chips, e.g. keys ['Cmd','K'] with a label.
- Required props (besides `component: "Kbd"` and `id`): keys

### Link

- Link(text: string, href: string, title?: string) — A link.
- A link. Only http, https and mailto URLs work. It opens in a new tab.
- Required props (besides `component: "Link"` and `id`): text, href

### LinkCard

- LinkCard(href: string, title: string, onClick?: action, description?: string, image?: string, domain?: string, favicon?: bool) — A preview of a URL: favicon and domain, title, description, thumbnail.
- Required props (besides `component: "LinkCard"` and `id`): href, title

### EntityCard

- EntityCard(title: string, actions?: {label, href?, variant?}[], onAction?: action, onClick?: action, subtitle?: string, description?: string, image?: string, meta?: string, badge?: {label, color?}, rating?: number, ratingCount?: number, href?: string, layout?: "vertical"|"horizontal", …) — A card for one product, place, person or listing: image, title, subtitle, description, a price or meta line, badge, rating and up to thre...
- Required props (besides `component: "EntityCard"` and `id`): title

### FollowUp

- FollowUp(items?: string|{label, message?}[], onFollowUp?: action, title?: string) — Suggested next prompts as pills; a click sends the pill's message as the user's next turn, no event needed.
- Required props (besides `component: "FollowUp"` and `id`): (none beyond `component`)

### Citation

- Citation(index?: number, title?: string, url?: string, label?: string, snippet?: string, source?: string) — An inline source marker ([1]) showing title, snippet and link on hover or click.
- Required props (besides `component: "Citation"` and `id`): (none beyond `component`)

### ProfileCard

- ProfileCard(name: string, company?: string, avatar?: string, location?: string, bio?: string, email?: string, phone?: string, website?: string, tags?: string[], stats?: {label, value}[], …) — Person card: avatar, name, role, company, location, bio, contacts, tags, stats.
- Required props (besides `component: "ProfileCard"` and `id`): name

### EventCard

- EventCard(title: string, date: string, time?: string, venue?: string, host?: string, description?: string, attendees?: number, image?: string, tags?: string[], actionLabel?: string, onAction?: action) — Event: date block, title, time, venue, host, attendees count, tags, RSVP action.
- Required props (besides `component: "EventCard"` and `id`): title, date

### ReceiptCard

- ReceiptCard(merchant: string, orderId?: string, date?: string, status?: string, items: {name, qty?, price, note?}[], currency?: string, tax?: number, shipping?: number, discount?: number, payment?: string) — Order receipt: merchant, order id, date, line items with qty and price, subtotal/tax/total, status.
- Required props (besides `component: "ReceiptCard"` and `id`): merchant, items

### RecipeCard

- RecipeCard(title: string, image?: string, time?: string, servings?: number, difficulty?: string, ingredients: string[], steps: string[], tags?: string[]) — Recipe: title, time/servings/difficulty, ingredient checklist and numbered steps.
- Required props (besides `component: "RecipeCard"` and `id`): title, ingredients, steps

### WeatherCard

- WeatherCard(location: string, temp: number, condition: string, icon?: string, high?: number, low?: number, feels?: number, humidity?: number, wind?: number, unit?: "C"|"F", hourly?: {label, temp, icon?, precip?}[], daily?: {label, min, max, icon?, precip?}[]) — Current weather hero with condition icon, temp, high/low, details, an hourly strip and daily forecast. icon: sun|cloud-sun|cloud|fog|driz...
- Required props (besides `component: "WeatherCard"` and `id`): location, temp, condition

### StockTicker

- StockTicker(symbol: string, name?: string, price: number, change?: number, changePct?: number, currency?: string, series?: number[], stats?: {label, value}[], sample?: bool) — Stock quote header: symbol, name, price, change and % change, sparkline, key stats. sample:true labels illustrative data.
- Required props (besides `component: "StockTicker"` and `id`): symbol, price

### Statistic

- Statistic(label: string, value: string, prefix?: string, suffix?: string, caption?: string, delta?: string, trend?: "up"|"down"|"flat", values?: number[], tone?: "default"|"success"|"warning"|"error", …) — One prominent figure with its label.
- Required props (besides `component: "Statistic"` and `id`): label, value

### Metrics

- Metrics(items: {label, value, delta?, direction?, tone?, hint?}[], variant?: "joined"|"split", …) — Headline figures side by side (MetricStrip).
- Required props (besides `component: "Metrics"` and `id`): items

### Table

- Table(title?: string, caption?: string, columns: {key, label, align?, format?, currency?, tones?}[], rows: object[], …) — Rows and columns read across and down: a comparison of options, a schedule, a price list.
- Required props (besides `component: "Table"` and `id`): columns, rows

### KeyValue

- KeyValue(title?: string, columns?: number, items: {label, value}[], …) — Facts about one thing as label / value pairs: a profile, a spec, an order, settings.
- Required props (besides `component: "KeyValue"` and `id`): items

### Steps

- Steps(title?: string, orientation?: "vertical"|"horizontal", items: {title, detail?, meta?, status?}[], …) — Ordered stages with a state each, drawn as a vertical or horizontal stepper.
- Required props (besides `component: "Steps"` and `id`): items

### Tag

- Tag(text: string, color?: "default"|"success"|"warning"|"error"|"info", icon?: string, …) — A short label with a semantic colour.
- Required props (besides `component: "Tag"` and `id`): text

### Code

- Code(code: string, language?: string, …) — A block of code with syntax highlighting and a copy button.
- Required props (besides `component: "Code"` and `id`): code

### MapView

- MapView(title?: string, markers: {id?, name, lat, lon, description?, category?}[], zoom?: number, …) — Interactive map (MapLibre) with numbered markers; fits all markers. markers [{name,lat,lon,description?}].
- Required props (besides `component: "MapView"` and `id`): markers

### LocationCard

- LocationCard(name: string, address?: string, lat: number, lon: number, category?: string, rating?: number, hours?: string) — Single place (venue, hotel, office): mini map, name, address, category, rating, actions.
- Required props (besides `component: "LocationCard"` and `id`): name, lat, lon

### PlaceList

- PlaceList(title?: string, places: {id?, name, lat, lon, description?, category?, address?, distanceKm?, rating?}[], source?: string, selected?: number, basemap?: "dark"|"streets"|"liberty", …) — Split view: ranked list of places linked to a map; hovering/clicking a row highlights its marker. selected (row index) starts with that r...
- Required props (besides `component: "PlaceList"` and `id`): places

### RouteMap

- RouteMap(title?: string, from: string, to: string, coordinates: number[][], distance?: string, duration?: string, …) — Map with a route line through coordinates [[lon,lat],...] plus start/end pins and distance/duration.
- Required props (besides `component: "RouteMap"` and `id`): from, to, coordinates

## Example (from `buildA2uiDocs`)

```json
Example 1: Weekly Trend — A single trend answer: a Heading whose subtitle states the takeaway, a Stat with its change, and a LineChart of two series.
[{"version":"1.0","createSurface":{"surfaceId":"weekly-trend","catalogId":"https://lobehub.com/a2ui/catalog/v1"}},{"version":"1.0","updateComponents":{"surfaceId":"weekly-trend","components":[{"id":"root","component":"Column","children":["head","stat","chart"]},{"id":"head","component":"Heading","text":"Weekly active users","subtitle":"Mobile overtook web in week 46"},{"id":"stat","component":"Stat","label":"This week","value":"48,210","delta":"+5.1%","trend":"up","caption":"Highest since launch"},{"id":"chart","component":"LineChart","title":"Web vs mobile","format":"compact","data":{"@path":"/weeks"}}]}},{"version":"1.0","updateDataModel":{"surfaceId":"weekly-trend","path":"/","value":{"weeks":[{"x":"W41","y":21000,"series":"Web"},{"x":"W41","y":17000,"series":"Mobile"},{"x":"W42","y":21500,"series":"Web"},{"x":"W42","y":18800,"series":"Mobile"},{"x":"W43","y":22100,"series":"Web"},{"x":"W43","y":20500,"series":"Mobile"},{"x":"W44","y":22400,"series":"Web"},{"x":"W44","y":22000,"series":"Mobile"},{"x":"W45","y":22800,"series":"Web"},{"x":"W45","y":23900,"series":"Mobile"},{"x":"W46","y":23000,"series":"Web"},{"x":"W46","y":25210,"series":"Mobile"}]}}}]
```
