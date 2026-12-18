# A2UI reference — Charts and media

Catalog: `https://lobehub.com/a2ui/catalog/v1` (A2UI 1.0, `@lobehub/a2ui` 1.11.0). Generated from `buildA2uiDocs` / the catalog schema; `?` marks optional props in signatures. Return to SKILL.md via `plugins__skill(name: "a2ui:a2ui")`.

Chart `data` shapes differ per chart (see each signature): most take `[{x, y, series?}]`, `PieChart` takes `[{label, value}]`, `SankeyChart` takes `links: [{source, target, value}]`, `CandlestickChart` takes `[{date, open, high, low, close}]`. `format` is `"number"|"currency"|"percent"|"compact"` where shown. Chart data may be a literal array or `{"@path": "/key"}`.

## Components

### LineChart

- LineChart(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {x, y, series?}[], curve?: bool, highlight?: string, …) — Trend over ordered x. data [{x,y,series?}]; one line per series.
- Required props (besides `component: "LineChart"` and `id`): data

### AreaChart

- AreaChart(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {x, y, series?}[], stacked?: bool, highlight?: string, …) — Filled trend for volumes or cumulative totals (traffic, signups); series stack. data [{x,y,series?}].
- Required props (besides `component: "AreaChart"` and `id`): data

### BarChart

- BarChart(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {x, y, series?}[], stacked?: bool, horizontal?: bool, highlight?: string, …) — Compare categories. data [{x,y,series?}]; series grouped side by side, or stacked:true. horizontal for long labels.
- Required props (besides `component: "BarChart"` and `id`): data

### PieChart

- PieChart(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {label, value}[], donut?: bool, centerLabel?: string, …) — Part-to-whole. data [{label,value}]; donut:true for a ring with center total.
- Required props (besides `component: "PieChart"` and `id`): data

### ScatterChart

- ScatterChart(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {x, y, label?, size?, series?}[], xLabel?: string, yLabel?: string, …) — Relationship between two numbers (price vs rating, effort vs impact). data [{x,y,label?,size?,series?}].
- Required props (besides `component: "ScatterChart"` and `id`): data

### RadarChart

- RadarChart(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {axis, value, series?}[], max?: number, …) — Multi-axis profile (scores per criterion for 2-3 options or people). data [{axis,value,series?}], values on a shared scale.
- Required props (besides `component: "RadarChart"` and `id`): data

### Heatmap

- Heatmap(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {x, y, value}[], …) — Matrix of values, e.g. day x hour. data [{x,y,value}] with x,y categories.
- Required props (besides `component: "Heatmap"` and `id`): data

### Gauge

- Gauge(title?: string, value: number, min?: number, max?: number, label?: string, format?: "number"|"currency"|"percent"|"compact") — Half-ring gauge for a single value within min..max (score, utilization).
- Required props (besides `component: "Gauge"` and `id`): value

### Treemap

- Treemap(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {name, value, group?}[], …) — Nested part-to-whole as rectangles. data [{name,value,group?}].
- Required props (besides `component: "Treemap"` and `id`): data

### SankeyChart

- SankeyChart(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, links: {source, target, value}[], …) — Flows between stages, e.g. budget or funnel paths. links [{source,target,value}].
- Required props (besides `component: "SankeyChart"` and `id`): links

### CandlestickChart

- CandlestickChart(title?: string, subtitle?: string, format?: "number"|"currency"|"percent"|"compact", unit?: string, data: {date, open, high, low, close}[], …) — OHLC price candles. data [{date,open,high,low,close}].
- Required props (besides `component: "CandlestickChart"` and `id`): data

### Chart

- Chart(type: "line"|"area"|"bar"|"donut"|"barList"|"scatter"|…, data: object[], index: string, categories?: string[], title?: string, subtitle?: string, format?: "number"|"compact"|"currency"|"percent", currency?: string, stacked?: bool, unit?: string, …) — A chart drawn with @lobehub/charts.
- Required props (besides `component: "Chart"` and `id`): type, data, index

### ImageGallery

- ImageGallery(images: {url, caption?}[], columns?: number) — Grid of images with captions.
- Required props (besides `component: "ImageGallery"` and `id`): images

### ImageGrid

- ImageGrid(images?: {url, description?, caption?, href?}[], columns?: number, layout?: "grid"|"bento", …) — A gallery of images in a grid.
- A gallery of images in a grid. A click opens the image full-screen, with arrows to the other images. layout "bento" makes the first image twice as large.
- Required props (besides `component: "ImageGrid"` and `id`): (none beyond `component`)

### VideoEmbed

- VideoEmbed(url: string, title?: string) — Embedded YouTube/Vimeo video by URL.
- Required props (besides `component: "VideoEmbed"` and `id`): url

### Math

- Math(value: string, block?: bool) — A TeX math formula, typeset with KaTeX.
- A TeX math formula, typeset with KaTeX. Set block to true for a centered formula on its own line.
- Required props (besides `component: "Math"` and `id`): value

## Example (from `buildA2uiDocs`)

```json
Example 1: Weekly Trend — A single trend answer: a Heading whose subtitle states the takeaway, a Stat with its change, and a LineChart of two series.
[{"version":"1.0","createSurface":{"surfaceId":"weekly-trend","catalogId":"https://lobehub.com/a2ui/catalog/v1"}},{"version":"1.0","updateComponents":{"surfaceId":"weekly-trend","components":[{"id":"root","component":"Column","children":["head","stat","chart"]},{"id":"head","component":"Heading","text":"Weekly active users","subtitle":"Mobile overtook web in week 46"},{"id":"stat","component":"Stat","label":"This week","value":"48,210","delta":"+5.1%","trend":"up","caption":"Highest since launch"},{"id":"chart","component":"LineChart","title":"Web vs mobile","format":"compact","data":{"@path":"/weeks"}}]}},{"version":"1.0","updateDataModel":{"surfaceId":"weekly-trend","path":"/","value":{"weeks":[{"x":"W41","y":21000,"series":"Web"},{"x":"W41","y":17000,"series":"Mobile"},{"x":"W42","y":21500,"series":"Web"},{"x":"W42","y":18800,"series":"Mobile"},{"x":"W43","y":22100,"series":"Web"},{"x":"W43","y":20500,"series":"Mobile"},{"x":"W44","y":22400,"series":"Web"},{"x":"W44","y":22000,"series":"Mobile"},{"x":"W45","y":22800,"series":"Web"},{"x":"W45","y":23900,"series":"Mobile"},{"x":"W46","y":23000,"series":"Web"},{"x":"W46","y":25210,"series":"Mobile"}]}}}]
```
