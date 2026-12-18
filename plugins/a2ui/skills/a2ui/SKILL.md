---
name: a2ui
description: Render rich visual or interactive A2UI 1.0 cards (dashboards, charts, tables, comparisons, forms) via plugins__a2ui__render. Read this skill before calling plugins__a2ui__render.
---

# A2UI cards

## When to use a card vs plain Markdown

Use `plugins__a2ui__render` when the answer is visual, structured or interactive: a KPI/dashboard, a chart, a comparison or data table, a timeline, or a form the user should fill in or click. Use plain Markdown for prose, a short list, a heading alone, code, or a single number — a card around one sentence adds nothing. One call draws one surface; split multi-facet answers into one component per facet inside the same card rather than several cards.

## Operations structure (A2UI 1.0)

Send `operations`: an array of messages, each `{"version": "1.0", ...}` with exactly one payload key, all naming the same `surfaceId`:

- `createSurface`: exactly one, first — `{"surfaceId": "my_card", "catalogId": "https://lobehub.com/a2ui/catalog/v1"}`. Pass `title` as a top-level tool argument (not inside `createSurface`). An empty `catalogId` is filled with `https://lobehub.com/a2ui/catalog/v1` by the tool.
- `updateComponents`: at least one — `{"surfaceId": "my_card", "components": [...]}`. `components` is a flat array (not nested); the component with `id: "root"` must exist and should be first, parents before children. Each component is `{"id": "unique_id", "component": "Name", ...props}` where `id` uses identifier characters only (letters, digits, underscores — no hyphens); ids are unique within one message and referenced by `child`/`children`/`trigger`/`content`. Props may bind to the data model with `{"@path": "/key"}` or call a function with `{"@call": "formatCurrency", "args": {...}}`.
- `updateDataModel` (optional): `{"surfaceId": "my-card", "path"?: "/key", "value": {...}}` supplying values the `@path` bindings read.

## Declarative actions (optional `actions` argument)

Pass a top-level `actions` object beside `operations` to declare, per event name, what a click does server-side. The key must match the `name` in the component's action event (for example `"action": {"event": {"name": "refresh", "context": {...}}}`). Each spec must set at least one of `tool`, `prompt`, `notice`, or `dataModel`:

- `tool` (string) + `arguments` (any JSON, usually an object): run that tool server-side. Alone this is a pure tool call — 0 LLM turns, the card stays interactive, and the tool result is available to templates.
- `prompt` (string): send this as the person's next turn. Alone this is a pure prompt, like the legacy behaviour (an event with no declared action sends its A2UI message as the prompt).
- Tool + prompt is a hybrid: the tool runs first, then the prompt is sent; if the tool fails, no prompt is sent and the person sees the error and can retry.
- `notice` (string): toast shown after a successful action.
- `dataModel` (JSON object): patch merged into the card's data model after the action, so bound values update live without a new card. Use it with a pure tool call to refresh the card in place.
- `receipt` (object, only rendered when `prompt` is non-empty): how the prompt appears in the conversation instead of a plain bubble. `title` is required; `subtitle`, `badge`, and `meta` (`[{label, value}]`) are optional. `style` is one of `"stamp"`, `"callout"`, `"ticket"`, `"command"`, `"compact"` (omit for the default); `tone` is one of `"neutral"`, `"info"`, `"success"`, `"warning"`, `"danger"` (omit for neutral).

Templates: `{{key}}` substitutes from the event context (put the clicked/bound values there, e.g. `"context": {"id": {"@path": "/selectedId"}}`), `{{action}}` is the event name, and `{{result}}` is the tool result string (hybrid/`dataModel`/`notice`). Inside `arguments` and `dataModel`, templates substitute inside JSON strings and are escaped safely. Unknown placeholders are left as-is.

```json
{
  "actions": {
    "refresh": {"tool": "plugins__example__fetch", "arguments": {"id": "{{id}}"}, "notice": "Refreshed", "dataModel": {"status": "{{result}}"}},
    "ask": {"prompt": "Tell me more about {{topic}}", "receipt": {"style": "callout", "tone": "info", "title": "About {{topic}}"}},
    "submit": {"tool": "plugins__example__save", "arguments": {"name": "{{name}}"}, "prompt": "Saved {{name}}: {{result}}", "receipt": {"style": "stamp", "tone": "success", "title": "Saved", "meta": [{"label": "Name", "value": "{{name}}"}]}}
  }
}
```

## Component and function index (@lobehub/a2ui 1.11.0)

### Components (`?` marks optional props; `id` refers to another component by its id):
- Text(text: string, variant?: "caption"|"body", …)
- Image(url: string, description?: string, fit?: "contain"|"cover"|"fill"|"none"|"scaleDown", variant?: "icon"|"avatar"|"smallFeature"|"mediumFeature"|"largeFeature"|"header", …)
- Icon(name: "accountCircle"|"add"|"arrowBack"|"arrowForward"|"attachFile"|"calendarToday"|…|string|{svgPath}, …) — A small muted line icon by a basic name, or a Lucide icon as 'lucide:<name>' (e.g. 'lucide:rocket').
- Video(url: string, posterUrl?: string, …)
- AudioPlayer(url: string, description?: string, …)
- Row(children: id[]|template, …) — A layout component that arranges its children horizontally.
- Column(children: id[]|template, …) — A layout component that arranges its children vertically.
- List(items?: string|{label, description?, icon?, value?}[], children?: id[]|template, action?: action, direction?: "vertical"|"horizontal", marker?: "bullet"|"number"|"rich"|"none", connector?: "none"|"solid", start?: number, maxMarkerSize?: number, …) — A list in a Card or next to another component; a plain list of text is markdown.
- Card(child: id, action?: action, …) — A card around one child; nested, a filled tile.
- Tabs(tabs: {title, child}[], …)
- Modal(trigger: id, content: id, …)
- Divider(axis?: "horizontal"|"vertical", …)
- Button(child: id, variant?: "default"|"primary"|"borderless", action: action, checks?: check[], …)
- TextField(label: string, value: string, placeholder?: string, variant?: "longText"|"number"|"shortText"|"obscured", checks?: check[], …)
- CheckBox(label: string, value: bool, checks?: check[], …)
- ChoicePicker(label?: string, variant?: "multipleSelection"|"mutuallyExclusive", options: {label, value}[], value: string[], displayStyle?: "checkbox"|"chips", filterable?: bool, checks?: check[], …) — A component that allows selecting one or more options from a list.
- Slider(label?: string, min?: number, max: number, value: number, steps?: number, checks?: check[], …)
- DateTimeInput(value: string, enableDate?: bool, enableTime?: bool, min?: object, max?: object, label?: string, checks?: check[], …)
- Heading(text: string, eyebrow?: string, subtitle?: string, level?: "1"|"2"|"3") — Surface title with optional eyebrow and subtitle.
- Section(eyebrow?: string, title: string, description?: string, children: id[]|template) — Titled group with eyebrow, title, description, and children.
- Title(text: string, color?: string, size?: "sm"|"md"|"lg"|"xl"|"2xl"|"3xl"|"4xl"|"5xl", …) — A heading in a Card or next to another component; a heading alone is markdown.
- Caption(text: string|number, color?: string, size?: "sm"|"md"|"lg", …) — Small secondary text: a hint under a control, or a label in a Row. `text` reads inline Markdown: `code`, **bold**, ~~strike~~ and [text](...
- Markdown(text: string, streaming?: bool) — A block of GitHub-flavored markdown.
- Stat(label: string, value: string|number, delta?: string, trend?: "up"|"down"|"flat", polarity?: "higher-is-better"|"lower-is-better"|"neutral", caption?: string, tone?: "default"|"positive"|"negative"|"warning"|"info"|"accent", icon?: string) — One numeric KPI: label, short value (number or <10 chars like '$84k'), optional delta (e.g. '+4.2%'), caption.
- StatGroup(items: {label, value, delta?, trend?, polarity?, tone?, caption?}[]) — Compact strip of several KPIs in one card.
- Sparkline(label?: string, values: number[], value?: string, delta?: string, tone?: "positive"|"negative"|"default") — Tiny trend with label and latest value; a compact KPI with history, fits in a Grid instead of Stat. values: numbers.
- DataTable(title?: string, columns: {key, label, format?, align?}[], rows: object[], searchable?: bool, pageSize?: number) — Sortable, filterable table (TanStack Table) whose "link" cells open a PR, branch, issue or other https page in a new tab.
- KeyValueList(title?: string, items: {label, value, hint?}[], columns?: number) — Label/value rows, e.g. specs or order details.
- Timeline(items: {title, time?, description?, status?, icon?}[]) — Vertical timeline of dated events or steps with status.
- Agenda(title?: string, days: {date, label?, events}[]) — Calendar agenda: days with timed events (conference, week plan, schedule).
- ComparisonTable(title?: string, options: string[], rows: {feature, values}[], highlight?: number) — Feature matrix comparing options side by side. options are the option names as strings; rows [{feature, values}] with one value per optio...
- Progress(label?: string, value: number, caption?: string, tone?: "accent"|"default"|"error"|"info"|"negative"|"positive"|"success"|"warning") — Labelled progress bar, value 0-100: goals, budgets used, completion, coverage.
- RadialProgress(label?: string, value: number, display?: string, tone?: "default"|"positive"|"negative"|"warning"|"info"|"accent") — Ring with centered value, value 0-100: a single score or percent complete.
- Rating(value: number, count?: number, label?: string) — Star rating (0-5) with optional review count: products, places, reviews.
- Avatar(name?: string, image?: string, subtitle?: string, size?: "sm"|"md"|"lg"|number, status?: "online"|"away"|"offline") — Person avatar (initials if no image) with name and subtitle: authors, owners, reviewers.
- AvatarGroup(people: {name, image?}[], max?: number, label?: string) — Overlapping avatar stack with +N overflow: attendees, team members, reviewers.
- TagList(tags: string[], tone?: "default"|"positive"|"negative"|"warning"|"info"|"accent") — Wrapping list of tags/chips.
- Badge(label: string, variant?: "soft"|"solid"|"outline", color?: "secondary"|"success"|"danger"|"warning"|"info"|"discovery", size?: "sm"|"md"|"lg", pill?: bool, …) — A small status pill.
- LineChart(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {x, y, series?}[], curve?: bool, highlight?: string, …) — Trend over ordered x. data [{x,y,series?}]; one line per series.
- AreaChart(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {x, y, series?}[], stacked?: bool, highlight?: string, …) — Filled trend for volumes or cumulative totals (traffic, signups); series stack. data [{x,y,series?}].
- BarChart(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {x, y, series?}[], stacked?: bool, horizontal?: bool, highlight?: string, …) — Compare categories. data [{x,y,series?}]; series grouped side by side, or stacked:true. horizontal for long labels.
- PieChart(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {label, value}[], donut?: bool, centerLabel?: string, …) — Part-to-whole. data [{label,value}]; donut:true for a ring with center total.
- ScatterChart(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {x, y, label?, size?, series?}[], xLabel?: string, yLabel?: string, …) — Relationship between two numbers (price vs rating, effort vs impact). data [{x,y,label?,size?,series?}].
- RadarChart(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {axis, value, series?}[], max?: number, …) — Multi-axis profile (scores per criterion for 2-3 options or people). data [{axis,value,series?}], values on a shared scale.
- Heatmap(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {x, y, value}[], …) — Matrix of values, e.g. day x hour. data [{x,y,value}] with x,y categories.
- Gauge(title?: string, value: number, min?: number, max?: number, label?: string, format?: "number"|"currency"|"percent"|"compact") — Half-ring gauge for a single value within min..max (score, utilization).
- Treemap(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {name, value, group?}[], …) — Nested part-to-whole as rectangles. data [{name,value,group?}].
- SankeyChart(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, links: {source, target, value}[], …) — Flows between stages, e.g. budget or funnel paths. links [{source,target,value}].
- CandlestickChart(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {date, open, high, low, close}[], …) — OHLC price candles. data [{date,open,high,low,close}].
- Alert(title: string, message?: string, tone?: "info"|"success"|"warning"|"error") — Inline alert with icon, title and message.
- Callout(title?: string, text?: string, icon?: string, actionLabel?: string, onAction?: action) — Highlighted tip or note with optional emoji/icon and a call to action.
- EmptyState(title: string, description?: string, icon?: string, actionLabel?: string, onAction?: action) — Empty or zero-results state with icon, title, hint and optional action: no matches, nothing scheduled, inbox zero.
- CodeBlock(code: string, language?: string, filename?: string) — Syntax-colored code with language label and copy button.
- Quote(text: string, author?: string, …) — Pull quote with attribution: testimonial, review, reviewer comment.
- Kbd(keys: string[], label?: string) — Keyboard shortcut chips, e.g. keys ['Cmd','K'] with a label.
- Link(text: string, href: string, title?: string) — A link.
- LinkCard(href: string, title: string, onClick?: action, description?: string, image?: string, domain?: string, favicon?: bool) — A preview of a URL: favicon and domain, title, description, thumbnail.
- Accordion(items: {title, text?, child?}[], multiple?: bool) — Collapsible items (FAQs, details, per-file notes); each has a title and either text or a child id.
- Grid(children: id[]|template, columns?: number, …) — Children in equal columns, e.g. two options side by side or a set of small cards.
- ListItem(label?: string, value?: string|number, action?: action, children?: id[]|template, description?: string, icon?: string, marker?: string, markerSize?: number, disabled?: bool) — An item of a List, with a label, a value on the right, a description, an icon and children.
- EntityCard(title: string, actions?: {label, href?, variant?}[], onAction?: action, onClick?: action, subtitle?: string, description?: string, image?: string, meta?: string, badge?: {label, color?}, rating?: number, ratingCount?: number, href?: string, layout?: "vertical"|"horizontal", …) — A card for one product, place, person or listing: image, title, subtitle, description, a price or meta line, badge, rating and up to thre...
- FollowUp(items?: string|{label, message?}[], onFollowUp?: action, title?: string) — Suggested next prompts as pills; a click sends the pill's message as the user's next turn, no event needed.
- Citation(index?: number, title?: string, url?: string, label?: string, snippet?: string, source?: string) — An inline source marker ([1]) showing title, snippet and link on hover or click.
- Form(children?: id[]|template, onSubmit?: action, label?: string, …) — A layout container that is a form.
- Label(text: string|number, htmlFor?: string, color?: string, size?: "3xs"|"2xs"|"xs"|"sm"|"md"|"lg", …) — The label of a form field.
- Select(label?: string, options?: string|{value, label?, description?}[], value?: string, checks?: {condition?, message?}[], placeholder?: string, name?: string, required?: bool, disabled?: bool, clearable?: bool, clearLabel?: string, searchable?: bool, icon?: string, block?: bool, size?: "sm"|"md"|"lg"|"xl", pill?: bool) — A dropdown list of options.
- RadioGroup(label?: string, options?: string|{value, label?, description?}[], value?: string, checks?: {condition?, message?}[], name?: string, direction?: "row"|"col", variant?: "list"|"pills"|"cards", disabled?: bool, required?: bool) — A group of radio buttons.
- Radio(label?: string, value?: string, disabled?: bool, required?: bool) — One radio button.
- SegmentedControl(label?: string, options?: string|{value, label?, description?}[], value?: string, checks?: {condition?, message?}[], block?: bool, variant?: "solid"|"soft"|"outline"|"ghost", disabled?: bool, size?: "sm"|"md"|"lg"|"xl", pill?: bool) — A row of segments.
- TextArea(label?: string, value?: string, checks?: {condition?, message?}[], placeholder?: string, rows?: number, maxRows?: number, autoResize?: bool, name?: string, required?: bool, disabled?: bool, invalid?: bool, size?: "sm"|"md"|"lg"|"xl", …) — A multi-line text input.
- Switch(label: string, value?: bool, description?: string) — On/off toggle with label and description.
- ChipSelect(label?: string, value?: string[], options: {value, label}[]) — Multi-select chips bound to a string-list path: extras, interests, dietary needs.
- DatePicker(label?: string, value?: string, placeholder?: string) — Date picker with calendar popover; value ISO date bound to a path.
- Combobox(label?: string, value?: string, options: {value, label}[], placeholder?: string) — Searchable dropdown for long option lists (countries, cities, timezones).
- ButtonGroup(label?: string, value?: string, options: {value, label}[]) — Segmented single-choice control; value bound to a path.
- Tooltip(trigger?: ComponentId, content?: ComponentId) — Shows `content` when the user points at or focuses `trigger`. `trigger`: one child id, a Text, Icon or Badge (not a Button or Link). `con...
- Popover(children?: id[]|template, open?: bool, showOnHover?: bool, hoverOpenDelay?: number) — A small overlay: exactly two children, one PopoverTrigger then one PopoverContent.
- PopoverTrigger(children?: id[]|template, block?: bool) — The trigger of a Popover.
- PopoverContent(children?: id[]|template, side?: "top"|"bottom"|"left"|"right", sideOffset?: number, …) — The body of a Popover.
- Skeleton(lines?: number, variant?: "text"|"card"|"chart") — Loading placeholder lines/blocks.
- Carousel(children?: id[]|template, activeIndex?: number, label?: string, visibleItems?: number, showArrows?: bool, previousLabel?: string, nextLabel?: string, snap?: "none"|"proximity"|"mandatory", snapAlign?: "start"|"center"|"end", …) — A horizontally scrolling row that snaps to its CarouselItem or CarouselMediaItem children, with arrows.
- CarouselItem(children?: id[]|template, …) — A slide of a Carousel.
- CarouselMediaItem(url: string, children?: id[]|template, onClick?: action, description?: string, href?: string, size?: "sm"|"md"|"lg", …) — A Carousel slide: an image with its children (a Caption, a Text) under it. size "sm" 160px, "md" 240px (default), "lg" 320px wide.
- ImageGallery(images: {url, caption?}[], columns?: number) — Grid of images with captions.
- ImageGrid(images?: {url, description?, caption?, href?}[], columns?: number, layout?: "grid"|"bento", …) — A gallery of images in a grid.
- VideoEmbed(url: string, title?: string) — Embedded YouTube/Vimeo video by URL.
- Math(value: string, block?: bool) — A TeX math formula, typeset with KaTeX.
- ProfileCard(name: string, company?: string, avatar?: string, location?: string, bio?: string, email?: string, phone?: string, website?: string, tags?: string[], stats?: {label, value}[], …) — Person card: avatar, name, role, company, location, bio, contacts, tags, stats.
- EventCard(title: string, date: string, time?: string, venue?: string, host?: string, description?: string, attendees?: number, image?: string, tags?: string[], actionLabel?: string, onAction?: action) — Event: date block, title, time, venue, host, attendees count, tags, RSVP action.
- ReceiptCard(merchant: string, orderId?: string, date?: string, status?: string, items: {name, qty?, price, note?}[], currency?: string, tax?: number, shipping?: number, discount?: number, payment?: string) — Order receipt: merchant, order id, date, line items with qty and price, subtotal/tax/total, status.
- RecipeCard(title: string, image?: string, time?: string, servings?: number, difficulty?: string, ingredients: string[], steps: string[], tags?: string[]) — Recipe: title, time/servings/difficulty, ingredient checklist and numbered steps.
- WeatherCard(location: string, temp: number, condition: string, icon?: string, high?: number, low?: number, feels?: number, humidity?: number, wind?: number, unit?: "C"|"F", hourly?: {label, temp, icon?, precip?}[], daily?: {label, min, max, icon?, precip?}[]) — Current weather hero with condition icon, temp, high/low, details, an hourly strip and daily forecast. icon: sun|cloud-sun|cloud|fog|driz...
- StockTicker(symbol: string, name?: string, price: number, change?: number, changePct?: number, currency?: string, series?: number[], stats?: {label, value}[], sample?: bool) — Stock quote header: symbol, name, price, change and % change, sparkline, key stats. sample:true labels illustrative data.
- MapView(title?: string, markers: {id?, name, lat, lon, description?, category?}[], zoom?: number, …) — Interactive map (MapLibre) with numbered markers; fits all markers. markers [{name,lat,lon,description?}].
- LocationCard(name: string, address?: string, lat: number, lon: number, category?: string, rating?: number, hours?: string) — Single place (venue, hotel, office): mini map, name, address, category, rating, actions.
- PlaceList(title?: string, places: {id?, name, lat, lon, description?, category?, address?, distanceKm?, rating?}[], source?: string, selected?: number, basemap?: "dark"|"streets"|"liberty", …) — Split view: ranked list of places linked to a map; hovering/clicking a row highlights its marker. selected (row index) starts with that r...
- RouteMap(title?: string, from: string, to: string, coordinates: number[][], distance?: string, duration?: string, …) — Map with a route line through coordinates [[lon,lat],...] plus start/end pins and distance/duration.
- Metrics(items: {label, value, delta?, direction?, tone?, hint?}[], variant?: "joined"|"split", …) — Headline figures side by side (MetricStrip).
- Chart(type: "line"|"area"|"bar"|"donut"|"barList"|"scatter"|…, data: object[], index: string, categories?: string[], title?: string, subtitle?: string, format?: "number"|"compact"|"currency"|"percent", currency?: string, stacked?: bool, unit?: string, …) — A chart drawn with @lobehub/charts.
- Statistic(label: string, value: string, prefix?: string, suffix?: string, caption?: string, delta?: string, trend?: "up"|"down"|"flat", values?: number[], tone?: "default"|"success"|"warning"|"error", …) — One prominent figure with its label.
- Table(title?: string, caption?: string, columns: {key, label, align?, format?, currency?, tones?}[], rows: object[], …) — Rows and columns read across and down: a comparison of options, a schedule, a price list.
- KeyValue(title?: string, columns?: number, items: {label, value}[], …) — Facts about one thing as label / value pairs: a profile, a spec, an order, settings.
- Steps(title?: string, orientation?: "vertical"|"horizontal", items: {title, detail?, meta?, status?}[], …) — Ordered stages with a state each, drawn as a vertical or horizontal stepper.
- Tag(text: string, color?: "default"|"success"|"warning"|"error"|"info", icon?: string, …) — A short label with a semantic colour.
- Collapse(title: string, child: id, defaultOpen?: bool, …) — A section whose content opens from its header.
- Code(code: string, language?: string, …) — A block of code with syntax highlighting and a copy button.
### Functions (`{"@call": name, "args": {...}}` wherever a dynamic value is accepted):
- required(value) → validationResult — Checks that the value is not null, undefined, or empty.
- regex(value, pattern) → validationResult — Checks that the value matches a regular expression string.
- length(value, min?, max?) → validationResult — Checks string length constraints.
- numeric(value, min?, max?) → validationResult — Checks numeric range constraints.
- email(value) → validationResult — Checks that the value is a valid email address.
- formatString(value) → string — Performs string interpolation of data model values and other functions in the catalog functions list and returns the resulting string.
- formatNumber(value, decimals?, grouping?) → string — Formats a number with the specified grouping and decimal precision.
- formatCurrency(value, currency, decimals?, grouping?) → string — Formats a number as a currency string.
- formatDate(value, format) → string — Formats a timestamp into a string using a pattern.
- pluralize(value, zero?, one?, two?, few?, many?, other) → string — Returns a localized string based on the Common Locale Data Repository (CLDR) plural category of the count (zero, one, two, few, many, oth...
- openUrl(url) → void — Opens the specified URL in a browser or handler (requires user activation).
- and(values) → boolean — Performs a logical AND operation on a list of boolean values.
- or(values) → boolean — Performs a logical OR operation on a list of boolean values.
- not(value) → boolean — Performs a logical NOT operation on a boolean value.

## Example

```json
[{"version":"1.0","createSurface":{"surfaceId":"weekly-trend","catalogId":"https://lobehub.com/a2ui/catalog/v1"}},{"version":"1.0","updateComponents":{"surfaceId":"weekly-trend","components":[{"id":"root","component":"Column","children":["head","stat","chart"]},{"id":"head","component":"Heading","text":"Weekly active users","subtitle":"Mobile overtook web in week 46"},{"id":"stat","component":"Stat","label":"This week","value":"48,210","delta":"+5.1%","trend":"up","caption":"Highest since launch"},{"id":"chart","component":"LineChart","title":"Web vs mobile","format":"compact","data":[{"x":"W41","y":21000,"series":"Web"},{"x":"W41","y":17000,"series":"Mobile"},{"x":"W42","y":23000,"series":"Web"},{"x":"W42","y":25210,"series":"Mobile"}]}]}}]
```

## Before guessing a schema, read the reference

Whenever you are unsure of a component's exact props, read its reference file first with `plugins__skill(name: "a2ui:a2ui", path: "references/...")` — `references/layout.md`, `references/data-display.md`, `references/charts-media.md`, or `references/forms-actions.md`. Invalid cards come back with errors; fix the `operations` from the error and the reference schema, then call `plugins__a2ui__render` again.
