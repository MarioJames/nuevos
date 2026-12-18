# A2UI reference — Forms and actions

Catalog: `https://lobehub.com/a2ui/catalog/v1` (A2UI 1.0, `@lobehub/a2ui` 1.11.0). Generated from `buildA2uiDocs` / the catalog schema; `?` marks optional props in signatures. Return to SKILL.md via `plugins__skill(name: "a2ui:a2ui")`.

Interactive controls. Bind editable values to the data model with `{"@path": "/key"}` (for example `value: {"@path": "/name"}`) so user input lands in the model. `action` is `{"event": {"name": "...", "context": {...}}}` to notify the agent, or `{"functionCall": {"@call": "openUrl", "args": {"url": "https://..."}}}` to run locally. `@checks` (shown as `checks` in signatures) use the validation functions below (`required`, `regex`, `length`, `numeric`, `email`): each entry is `{"condition": {"@call": "email", "args": {"value": {"@path": "/email"}}}, "message": "..."}`.

## Declarative `actions` (top-level render argument)

By default an event with no declared action sends its A2UI message as the person's next prompt. To handle an event deterministically, pass `actions` beside `operations` in `plugins__a2ui__render`: an object keyed by event `name`, where each spec sets at least one of `tool`, `prompt`, `notice`, or `dataModel` (an empty action name or spec, `arguments` without `tool`, invalid `arguments` JSON, a non-object `dataModel`, or an invalid `receipt` fails the render call). The server stores the spec with the card and executes it on click — tool names and prompts never come from the client.

Spec fields:

- `tool`: tool name to run server-side; `arguments`: its JSON arguments (usually an object). Templates inside JSON strings substitute safely (values are re-escaped, never spliced raw).
- `prompt`: message sent as the next user turn.
- `notice`: toast shown to the person after success.
- `dataModel`: JSON object patch merged into the card data model after the action; bound components update live and the card stays interactive.
- `receipt`: optional presentation of the prompt in the conversation (below).

The three modes:

- Pure tool call (0 LLM turns): `{"tool": "...", "arguments": {...}, "notice": "...", "dataModel": {...}}` with no `prompt`. The tool runs, the card updates in place from `dataModel`, and the person can click again.
- Pure prompt: `{"prompt": "...", "receipt": {...}}` with no `tool`. The rendered prompt goes to the agent; the receipt (if any) replaces the plain bubble.
- Hybrid: `{"tool": "...", "arguments": {...}, "prompt": "... {{result}} ..."}`. The tool runs first and `{{result}}` holds its result string for the prompt, notice, `dataModel`, and receipt. If the tool errors, nothing is sent — the person sees the error toast and the card stays usable for a retry.

Templates usable in `prompt`, `notice`, `receipt` strings, `arguments`, and `dataModel`: `{{key}}` from the event `context` (put bound values there, e.g. `"context": {"id": {"@path": "/selectedId"}}`; numbers/booleans stringify, objects/arrays become compact JSON), `{{action}}` for the event name, and `{{result}}` after a tool call. Unknown placeholders are left untouched.

Receipt presets: `style` is `"stamp"`, `"callout"`, `"ticket"`, `"command"`, or `"compact"` (omit for the default look); `tone` is `"neutral"`, `"info"`, `"success"`, `"warning"`, or `"danger"` (omit for neutral). `title` is required; `subtitle`, `badge`, and `meta` (`[{"label": "...", "value": "..."}]`) are optional, and all of them accept templates. A receipt renders only when the resulting `prompt` is non-empty — pure tool/notice actions never show one.

## Components

### Button

- Button(child: id, variant?: "default"|"primary"|"borderless", action: action, checks?: check[], …)
- Required props (besides `component: "Button"` and `id`): (none beyond `component`)

### ButtonGroup

- ButtonGroup(label?: string, value?: string, options: {value, label}[]) — Segmented single-choice control; value bound to a path.
- Required props (besides `component: "ButtonGroup"` and `id`): options

### TextField

- TextField(label: string, value: string, placeholder?: string, variant?: "longText"|"number"|"shortText"|"obscured", checks?: check[], …)
- Required props (besides `component: "TextField"` and `id`): (none beyond `component`)

### CheckBox

- CheckBox(label: string, value: bool, checks?: check[], …)
- Required props (besides `component: "CheckBox"` and `id`): (none beyond `component`)

### ChoicePicker

- ChoicePicker(label?: string, variant?: "multipleSelection"|"mutuallyExclusive", options: {label, value}[], value: string[], displayStyle?: "checkbox"|"chips", filterable?: bool, checks?: check[], …) — A component that allows selecting one or more options from a list.
- Required props (besides `component: "ChoicePicker"` and `id`): (none beyond `component`)

### Slider

- Slider(label?: string, min?: number, max: number, value: number, steps?: number, checks?: check[], …)
- Required props (besides `component: "Slider"` and `id`): (none beyond `component`)

### DateTimeInput

- DateTimeInput(value: string, enableDate?: bool, enableTime?: bool, min?: object, max?: object, label?: string, checks?: check[], …)
- Required props (besides `component: "DateTimeInput"` and `id`): (none beyond `component`)

### Form

- Form(children?: id[]|template, onSubmit?: action, label?: string, …) — A layout container that is a form.
- A layout container that is a form. It sends onSubmit when the user submits (a Button with submit true, or Enter in a field). Put its field values in the event context with { "@path": "/x" }.
- Required props (besides `component: "Form"` and `id`): (none beyond `component`)

### Label

- Label(text: string|number, htmlFor?: string, color?: string, size?: "3xs"|"2xs"|"xs"|"sm"|"md"|"lg", …) — The label of a form field.
- Required props (besides `component: "Label"` and `id`): text

### Select

- Select(label?: string, options?: string|{value, label?, description?}[], value?: string, checks?: {condition?, message?}[], placeholder?: string, name?: string, required?: bool, disabled?: bool, clearable?: bool, clearLabel?: string, searchable?: bool, icon?: string, block?: bool, size?: "sm"|"md"|"lg"|"xl", pill?: bool) — A dropdown list of options.
- A dropdown list of options. Bind value with { "@path": "/x" } to read the chosen option. Give it a label.
- Required props (besides `component: "Select"` and `id`): (none beyond `component`)

### RadioGroup

- RadioGroup(label?: string, options?: string|{value, label?, description?}[], value?: string, checks?: {condition?, message?}[], name?: string, direction?: "row"|"col", variant?: "list"|"pills"|"cards", disabled?: bool, required?: bool) — A group of radio buttons.
- A group of radio buttons. The user chooses one option. Bind value with { "@path": "/x" } to read it. Give it a label.
- Required props (besides `component: "RadioGroup"` and `id`): (none beyond `component`)

### Radio

- Radio(label?: string, value?: string, disabled?: bool, required?: bool) — One radio button.
- One radio button. Use RadioGroup instead, because it keeps the chosen value.
- Required props (besides `component: "Radio"` and `id`): (none beyond `component`)

### SegmentedControl

- SegmentedControl(label?: string, options?: string|{value, label?, description?}[], value?: string, checks?: {condition?, message?}[], block?: bool, variant?: "solid"|"soft"|"outline"|"ghost", disabled?: bool, size?: "sm"|"md"|"lg"|"xl", pill?: bool) — A row of segments.
- A row of segments. The user chooses one option. Use it for 2 to 5 short options. Bind value with { "@path": "/x" } to read it.
- Required props (besides `component: "SegmentedControl"` and `id`): (none beyond `component`)

### TextArea

- TextArea(label?: string, value?: string, checks?: {condition?, message?}[], placeholder?: string, rows?: number, maxRows?: number, autoResize?: bool, name?: string, required?: bool, disabled?: bool, invalid?: bool, size?: "sm"|"md"|"lg"|"xl", …) — A multi-line text input.
- A multi-line text input. Bind value with { "@path": "/x" } to read what the user typed. Give it a label.
- Required props (besides `component: "TextArea"` and `id`): (none beyond `component`)

### Switch

- Switch(label: string, value?: bool, description?: string) — On/off toggle with label and description.
- Required props (besides `component: "Switch"` and `id`): label

### ChipSelect

- ChipSelect(label?: string, value?: string[], options: {value, label}[]) — Multi-select chips bound to a string-list path: extras, interests, dietary needs.
- Required props (besides `component: "ChipSelect"` and `id`): options

### DatePicker

- DatePicker(label?: string, value?: string, placeholder?: string) — Date picker with calendar popover; value ISO date bound to a path.
- Required props (besides `component: "DatePicker"` and `id`): (none beyond `component`)

### Combobox

- Combobox(label?: string, value?: string, options: {value, label}[], placeholder?: string) — Searchable dropdown for long option lists (countries, cities, timezones).
- Required props (besides `component: "Combobox"` and `id`): options

## Catalog functions

Call as `{"@call": name, "args": {...}}` wherever a dynamic value is accepted; in `checks` and actions per the intro above.

- and(values) → boolean — Performs a logical AND operation on a list of boolean values.
- email(value) → validationResult — Checks that the value is a valid email address.
- formatCurrency(value, currency, decimals?, grouping?) → string — Formats a number as a currency string.
- formatDate(value, format) → string — Formats a timestamp into a string using a pattern.
- formatNumber(value, decimals?, grouping?) → string — Formats a number with the specified grouping and decimal precision.
- formatString(value) → string — Performs string interpolation of data model values and other functions in the catalog functions list and returns the resulting string.
- length(value, min?, max?) → validationResult — Checks string length constraints.
- not(value) → boolean — Performs a logical NOT operation on a boolean value.
- numeric(value, min?, max?) → validationResult — Checks numeric range constraints.
- openUrl(url) → void — Opens the specified URL in a browser or handler (requires user activation).
- or(values) → boolean — Performs a logical OR operation on a list of boolean values.
- pluralize(value, zero?, one?, two?, few?, many?, other) → string — Returns a localized string based on the Common Locale Data Repository (CLDR) plural category of the count (zero, one, two, few, many, oth...
- regex(value, pattern) → validationResult — Checks that the value matches a regular expression string.
- required(value) → validationResult — Checks that the value is not null, undefined, or empty.

## Example (from `buildA2uiDocs`)

```json
Example 1: Interactive Button — Simple example demonstrating basic catalog components.
[{"version":"1.0","createSurface":{"surfaceId":"gallery-interactive-button","catalogId":"https://lobehub.com/a2ui/catalog/v1"}},{"version":"1.0","updateComponents":{"surfaceId":"gallery-interactive-button","components":[{"id":"root","component":"Column","children":["title","action_button"],"justify":"center","align":"center"},{"id":"title","component":"Text","text":"Click the button below","variant":"body"},{"id":"action_button","component":"Button","child":"button_label","variant":"primary","action":{"event":{"name":"button_clicked","context":{}}}},{"id":"button_label","component":"Text","text":"Click Me"}]}}]
```
