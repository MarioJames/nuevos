# A2UI reference — Layout and basic elements

Catalog: `https://lobehub.com/a2ui/catalog/v1` (A2UI 1.0, `@lobehub/a2ui` 1.11.0). Generated from `buildA2uiDocs` / the catalog schema; `?` marks optional props in signatures. Return to SKILL.md via `plugins__skill(name: "a2ui:a2ui")`.

Containers, text, images and overlays. `children`/`child`/`trigger`/`content` values are component ids (strings) defined in the same `updateComponents` list, or a template `{"path": "/items", "componentId": "item-template"}` for repeated children. `root` must be the first component. Every dynamic prop may be a literal, `{"@path": "/key"}` bound to the data model, or `{"@call": "formatString", "args": {...}}`.

## Components

### Text

- Text(text: string, variant?: "caption"|"body", …)
- Required props (besides `component: "Text"` and `id`): text

### Image

- Image(url: string, description?: string, fit?: "contain"|"cover"|"fill"|"none"|"scaleDown", variant?: "icon"|"avatar"|"smallFeature"|"mediumFeature"|"largeFeature"|"header", …)
- Required props (besides `component: "Image"` and `id`): url

### Icon

- Icon(name: "accountCircle"|"add"|"arrowBack"|"arrowForward"|"attachFile"|"calendarToday"|…|string|{svgPath}, …) — A small muted line icon by a basic name, or a Lucide icon as 'lucide:<name>' (e.g. 'lucide:rocket').
- Required props (besides `component: "Icon"` and `id`): name

### Video

- Video(url: string, posterUrl?: string, …)
- Required props (besides `component: "Video"` and `id`): url

### AudioPlayer

- AudioPlayer(url: string, description?: string, …)
- Required props (besides `component: "AudioPlayer"` and `id`): url

### Row

- Row(children: id[]|template, …) — A layout component that arranges its children horizontally.
- Required props (besides `component: "Row"` and `id`): children

### Column

- Column(children: id[]|template, …) — A layout component that arranges its children vertically.
- Required props (besides `component: "Column"` and `id`): children

### List

- List(items?: string|{label, description?, icon?, value?}[], children?: id[]|template, action?: action, direction?: "vertical"|"horizontal", marker?: "bullet"|"number"|"rich"|"none", connector?: "none"|"solid", start?: number, maxMarkerSize?: number, …) — A list in a Card or next to another component; a plain list of text is markdown.
- Required props (besides `component: "List"` and `id`): (none beyond `component`)

### Card

- Card(child: id, action?: action, …) — A card around one child; nested, a filled tile.
- Required props (besides `component: "Card"` and `id`): child

### Tabs

- Tabs(tabs: {title, child}[], …)
- Required props (besides `component: "Tabs"` and `id`): tabs

### Modal

- Modal(trigger: id, content: id, …)
- Required props (besides `component: "Modal"` and `id`): trigger, content

### Divider

- Divider(axis?: "horizontal"|"vertical", …)
- Required props (besides `component: "Divider"` and `id`): (none beyond `component`)

### Heading

- Heading(text: string, eyebrow?: string, subtitle?: string, level?: "1"|"2"|"3") — Surface title with optional eyebrow and subtitle.
- Required props (besides `component: "Heading"` and `id`): text

### Section

- Section(eyebrow?: string, title: string, description?: string, children: id[]|template) — Titled group with eyebrow, title, description, and children.
- Required props (besides `component: "Section"` and `id`): title, children

### Title

- Title(text: string, color?: string, size?: "sm"|"md"|"lg"|"xl"|"2xl"|"3xl"|"4xl"|"5xl", …) — A heading in a Card or next to another component; a heading alone is markdown.
- Required props (besides `component: "Title"` and `id`): text

### Caption

- Caption(text: string|number, color?: string, size?: "sm"|"md"|"lg", …) — Small secondary text: a hint under a control, or a label in a Row. `text` reads inline Markdown: `code`, **bold**, ~~strike~~ and [text](...
- Required props (besides `component: "Caption"` and `id`): text

### Markdown

- Markdown(text: string, streaming?: bool) — A block of GitHub-flavored markdown.
- A block of GitHub-flavored markdown. Use it only next to other components, for example in a table cell or next to a chart. Markdown alone goes outside the fence.
- Required props (besides `component: "Markdown"` and `id`): text

### Grid

- Grid(children: id[]|template, columns?: number, …) — Children in equal columns, e.g. two options side by side or a set of small cards.
- Required props (besides `component: "Grid"` and `id`): children

### ListItem

- ListItem(label?: string, value?: string|number, action?: action, children?: id[]|template, description?: string, icon?: string, marker?: string, markerSize?: number, disabled?: bool) — An item of a List, with a label, a value on the right, a description, an icon and children.
- Required props (besides `component: "ListItem"` and `id`): (none beyond `component`)

### Tooltip

- Tooltip(trigger?: ComponentId, content?: ComponentId) — Shows `content` when the user points at or focuses `trigger`. `trigger`: one child id, a Text, Icon or Badge (not a Button or Link). `con...
- Required props (besides `component: "Tooltip"` and `id`): (none beyond `component`)

### Popover

- Popover(children?: id[]|template, open?: bool, showOnHover?: bool, hoverOpenDelay?: number) — A small overlay: exactly two children, one PopoverTrigger then one PopoverContent.
- Required props (besides `component: "Popover"` and `id`): (none beyond `component`)

### PopoverTrigger

- PopoverTrigger(children?: id[]|template, block?: bool) — The trigger of a Popover.
- The trigger of a Popover. Its children are the label of the trigger: a Text or an Icon. Do not put a Button in it, because the trigger is already a button.
- Required props (besides `component: "PopoverTrigger"` and `id`): (none beyond `component`)

### PopoverContent

- PopoverContent(children?: id[]|template, side?: "top"|"bottom"|"left"|"right", sideOffset?: number, …) — The body of a Popover.
- The body of a Popover. It shows only when the Popover is open.
- Required props (besides `component: "PopoverContent"` and `id`): (none beyond `component`)

### Skeleton

- Skeleton(lines?: number, variant?: "text"|"card"|"chart") — Loading placeholder lines/blocks.
- Required props (besides `component: "Skeleton"` and `id`): (none beyond `component`)

### Carousel

- Carousel(children?: id[]|template, activeIndex?: number, label?: string, visibleItems?: number, showArrows?: bool, previousLabel?: string, nextLabel?: string, snap?: "none"|"proximity"|"mandatory", snapAlign?: "start"|"center"|"end", …) — A horizontally scrolling row that snaps to its CarouselItem or CarouselMediaItem children, with arrows.
- Required props (besides `component: "Carousel"` and `id`): (none beyond `component`)

### CarouselItem

- CarouselItem(children?: id[]|template, …) — A slide of a Carousel.
- Required props (besides `component: "CarouselItem"` and `id`): (none beyond `component`)

### CarouselMediaItem

- CarouselMediaItem(url: string, children?: id[]|template, onClick?: action, description?: string, href?: string, size?: "sm"|"md"|"lg", …) — A Carousel slide: an image with its children (a Caption, a Text) under it. size "sm" 160px, "md" 240px (default), "lg" 320px wide.
- Required props (besides `component: "CarouselMediaItem"` and `id`): url

### Accordion

- Accordion(items: {title, text?, child?}[], multiple?: bool) — Collapsible items (FAQs, details, per-file notes); each has a title and either text or a child id.
- Required props (besides `component: "Accordion"` and `id`): items

### Collapse

- Collapse(title: string, child: id, defaultOpen?: bool, …) — A section whose content opens from its header.
- Required props (besides `component: "Collapse"` and `id`): title, child

## Example (from `buildA2uiDocs`)

```json
Example 1: Simple Text — Simple example demonstrating basic catalog components.
[{"version":"1.0","createSurface":{"surfaceId":"gallery-simple-text","catalogId":"https://lobehub.com/a2ui/catalog/v1"}},{"version":"1.0","updateComponents":{"surfaceId":"gallery-simple-text","components":[{"id":"root","component":"Text","text":"# Hello, Minimal Catalog!"}]}}]
```
