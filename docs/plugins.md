# Plugins for nuevos

This document is the specification a company follows to write a plugin for
nuevos. A complete example package is in [examples/expense/](examples/expense/).

## 1. Overview

A plugin is a package in the open format
[Agent Plugins 1.1.0](https://agent-plugins.org). Skills and remote servers are
written as the standard says. Everything nuevos adds lives in the namespace
`io.github.mariojames.nuevos` (the `extensions` field of the standard).

| Part | Where it is written | Source |
| --- | --- | --- |
| Name, title, version, description, author | `plugin.json` | Standard |
| Skills | `skills/<name>/SKILL.md` | Standard |
| Remote servers | `mcp.json` | Standard |
| Values a person fills in (`${KEY}`) and sign-in | Server `url` and `headers` | Nuevos |
| Agents (assistants) | `io.github.mariojames.nuevos/agents/*.md` | Nuevos |
| Page | `app` in the namespace in `plugin.json` | Nuevos |
| Permissions | `permissions` in the namespace in `plugin.json` | Nuevos |
| Plugin token | `token` in the namespace of one server in `mcp.json`; `app.token()` in a page | Nuevos |

Not supported: a server that starts a program on the nuevos server (`stdio`),
hooks, and other parts of the standard that nuevos does not use. Such a part is
listed as skipped when the package is installed. The rest of the package works
as usual.

Other hosts ignore the `extensions` namespace, as the standard requires. The
same package therefore works in those hosts, with its skills and servers.

Nuevos also reads the plugin folders of Claude Code (`.claude-plugin/`) and
Codex (`.codex-plugin/`). This document covers only the open format.

## 2. The package

A package is a zip archive (or a single `SKILL.md` file). One folder that wraps
the whole archive is removed. An archive can hold several plugins, at most 50.

```text
expense/
├── plugin.json
├── skills/
│   └── submit-expense/
│       ├── SKILL.md
│       └── policy.md
├── mcp.json
├── io.github.mariojames.nuevos/
│   └── agents/
│       └── finance-helper.md
└── assets/icon.png
```

`plugin.json` for a complete plugin:

```json
{
  "$schema": "https://agent-plugins.org/schemas/1.1.0/plugin.schema.json",
  "name": "expense",
  "displayName": "Expenses",
  "version": "1.0.0",
  "description": "Look up and submit expenses",
  "author": { "name": "Finance IT" },
  "extensions": {
    "io.github.mariojames.nuevos": {
      "permissions": { "knowledge:read": "all", "knowledge:write": "own" },
      "app": { "url": "https://expense.example.com/nuevos", "icon": "Banknote", "area": "app" }
    }
  }
}
```

`mcp.json` for its server:

```json
{
  "$schema": "https://agent-plugins.org/schemas/1.1.0/mcp.schema.json",
  "mcpServers": {
    "expense": {
      "type": "streamable-http",
      "url": "https://expense.example.com/mcp",
      "headers": { "X-Tenant": "${TENANT_CODE}" },
      "extensions": { "io.github.mariojames.nuevos": { "token": true } }
    }
  }
}
```

Rules for `plugin.json`:

- `name` is required: 1 to 64 characters; only lowercase letters, digits, `-`
  and `.`; the first and last character are a letter or a digit; `--` and `..`
  are not allowed. The name `callback` is refused at install.
- `$schema` is required and must be exactly one of
  `https://agent-plugins.org/schemas/1.0.0/plugin.schema.json` or
  `https://agent-plugins.org/schemas/1.1.0/plugin.schema.json`. Any other value
  refuses the whole package (error `bad_plugin`: `plugin "<name>" is refused: ...`).
- `version`, `displayName`, `description`, `homepage`, `repository`, `license`,
  `privacyPolicyUrl` and `termsOfServiceUrl` must be strings when present.
  `author` must be an object that holds only `name`, `email` and `url`, each a
  string. `keywords` must be a list of strings. `extensions` must be an object
  whose values are objects. Breaking one of these rules refuses the whole
  package with the same error.

Rules for `mcp.json`:

- `$schema` must name the same version as `plugin.json`, for example
  `https://agent-plugins.org/schemas/1.1.0/mcp.schema.json`. The file may hold
  only `$schema` and `mcpServers`.
- A remote server entry may hold only `type`, `url`, `headers` and
  `extensions`. A wrong `mcp.json` skips the servers of the package (listed as
  skipped); the rest of the package works.

Size limits (error `too_large` over a limit):

| Limit | Value |
| --- | --- |
| File given for install, as it arrives or as downloaded | 20 MB |
| Files of an archive together, uncompressed | 20 MB |
| Files in an archive | 25,000 |
| Plugins in an archive | 50 |
| Files of one plugin | 500 |
| Size of one plugin | 10 MB |

Paths in the archive must stay below the package root. An absolute path, a path
with `..` or a NUL character, or a path that appears twice refuses the archive
(error `bad_plugin`). Symbolic links are ignored.

How it is installed:

- Workspace plugin: the owner of the workspace uploads the zip file (or a
  single `SKILL.md`), or gives an `https` address that returns one of them.
  A GitHub address of a repository, a folder in one, or a `SKILL.md` in one is
  accepted too. When an archive holds several plugins and the install names
  none, nuevos installs none and returns the plugins found, so the owner can
  choose.
- Company plugin: the operator puts one folder per plugin in `plugins.dir` and
  names, in `plugins.allow`, the workspaces that may use each plugin (or `*`
  for every workspace). A folder must hold exactly one plugin, and every plugin
  in the folder must be named in `allow`. A plugin of the company is always on
  and cannot be changed or removed in the workspace.

## 3. What agents get

### Skills

A skill is `skills/<skill>/SKILL.md`. The file begins with front matter between
two `---` lines:

- `name`: required; lowercase letters, digits and `-`, starting with a letter
  or digit; at most 64 characters.
- `description`: required; at most 1024 characters.
- The body after the front matter is the instructions.

A skill without front matter, with a bad `name` or `description`, or with a
`name` that another skill of the plugin already has is skipped (listed as
skipped); the rest works.

Agents see the name and description of every skill they may use, as
`<plugin>:<skill>`. When a task fits, the agent reads the instructions of the
skill, and then a file of the skill by its path. A file read this way is cut
at 100,000 characters; a binary file cannot be read as text this way.

When a sandbox is available, the files of the plugin are in the sandbox below
`/plugins/<plugin>/`, at the path they have in the package (for example
`/plugins/expense/skills/submit-expense/policy.md`). Scripts of a skill run in
that sandbox. The sandbox has no network out; a skill reaches your systems
through the servers of the plugin. In instructions, `${CLAUDE_PLUGIN_ROOT}` and
`${PLUGIN_ROOT}` are replaced with `/plugins/<plugin>`.

### Servers

A server is a remote MCP server in `mcp.json`. Only remote servers work:

- `type` is `streamable-http` (or `http`, or omitted) for the streamable HTTP
  transport, or `sse` for the older transport with a separate event stream.
  Any other `type` is skipped as unsupported. A `stdio` server, and a server
  without a `url`, is skipped as local: it asks to start a program.
- `url` is an `https` address (or `http` to `localhost`, an IP host, or a host
  placeholder with a default). It must not hold user information, a fragment,
  spaces or control characters.
- `headers` holds string values under valid header names. A header name that
  appears twice (in any letter case), or a value with a line break or a control
  character other than a tab, makes the server invalid (skipped).

Every tool of a connected server becomes a tool for the agent, named for the
model as `plugins__<service>__<tool>` when the server has the same name as the
plugin, and as `plugins__<plugin>-<service>__<tool>` otherwise; characters
other than letters, digits, `_` and `-` become `-`, and a name longer than the
64 characters that model providers accept is shortened with a hash at the end.

A tool counts as read-only only when your server marks it with `readOnlyHint`.
A tool that is not marked read-only counts as a tool that changes something:
it needs write rights, and the person or caller of a run can ask to be asked
before each such call (`approve: "changes"` for all of them, or the model name
of the tool in `approve_tools`). `idempotentHint` alone does not make a tool
read-only; it only allows the call to be sent again when its outcome is unknown
after an interruption.

When a conversation has more than 30 connected tools, plugins offer three
tools instead of all of them: `plugins__find_tools`, `plugins__use_tool` (for
tools that change nothing) and `plugins__change_with_tool`. The agent first
finds tools by a few words (at most 10 are returned), then calls one. Your
server does nothing for this.

### Sign-in of each person

Every person connects to a server for themselves. What a person has is stored
encrypted and is never shown again.

- OAuth: when your server offers the standard MCP OAuth sign-in, the person
  signs in in a browser at your authorization server. Nuevos registers itself
  there as a client, holds the tokens, and renews them.
- Access key: the person can instead enter an access key, which nuevos sends
  as `Authorization: Bearer <key>`.
- Values: write `${KEY}` or `${KEY:-default}` in the `url` and in header
  values. The person fills in each value before connecting; a default is used
  when the value is empty. A value that is not declared in the package is
  secret and required (a default satisfies it). A `${KEY}` in the host of the
  address needs a default. A header whose filled value is empty is not sent.
  Secret values are kept out of errors.
- Shared key of a company plugin: for a plugin of the company, each value can
  come from the secret `<plugin>/<KEY>` of the `plugins` settings section
  (`nuevos secret set plugins expense/TENANT_CODE`), instead of from the
  person, when the operator has set it.

When an update moves a server to another address, what people saved for the
plugin (values and sign-ins) is deleted, and they connect again.

### Agents

An agent of a plugin is a Markdown file directly in
`io.github.mariojames.nuevos/agents/`. The file begins with front matter with
`name` and `description`, and the body is the instructions:

- `name` comes from the front matter, or from the file name without `.md`;
  letters, digits, `_` and `-`, starting with a letter or digit, at most 64
  characters. `description` and a non-empty body are required. A file that
  breaks these rules is skipped.

An agent of a plugin appears in the list of agents (as `<plugin>:<agent>`) and
can be talked to like any other agent. Nobody can change it in nuevos; change
the package to change it.

A plugin that is newly installed, and a server that is newly connected, count
in new conversations. A conversation keeps the tools and files it started
with.

## 4. The page

The standard has no interface. A plugin can declare one page, in `plugin.json`:

```json
"app": { "url": "https://expense.example.com/nuevos", "icon": "Banknote", "area": "app" }
```

| Field | Required | Rule |
| --- | --- | --- |
| `url` | Yes | An `https` address with a host; at most 2000 characters; no `#`, no user information, no spaces or control characters. `http` is allowed only for `localhost` or `127.0.0.1`. |
| `icon` | No | One of the 26 icon names below. Empty, or any other name that starts with a capital letter and holds only letters and digits (at most 41 characters), shows the `AppWindow` icon. A name that breaks that form makes the page invalid. |
| `area` | No | `app` (the default) or `settings`. |

The 26 icons are: `AppWindow` (the default), `Banknote`, `BarChart3`,
`BookOpen`, `Bot`, `Briefcase`, `Calendar`, `ClipboardList`, `Cloud`,
`Database`, `FileText`, `Folder`, `Globe`, `Headphones`, `Image`, `Inbox`,
`Mail`, `Map`, `MessageSquare`, `Package`, `Phone`, `ShoppingCart`, `Table`,
`Truck`, `Users`, `Wrench`.

A page whose `url`, `icon` or `area` breaks these rules is skipped (listed as
skipped); the rest of the package works.

Where the page appears: area `app` adds an entry to the Apps group of the main
menu, at `/plugins/<plugin>/app`; area `settings` adds it to the settings
area, at `/settings/plugins/<plugin>/app`. The page itself is deployed by you,
at the `url`; nuevos only opens it.

### The script

Load the script from nuevos, with no other dependencies, and connect:

```html
<script src="https://<nuevos address>/nuevos-app.js"></script>
<script type="module">
  const app = await nuevos.connect();
</script>
```

`nuevos.connect()` resolves to the app object. Outside a page opened in
nuevos it rejects with `this page is not open in nuevos`.

`app.context` holds:

| Field | Meaning |
| --- | --- |
| `app` | The name of the plugin. |
| `language` | The language of the interface. |
| `path` | Where in the page the person is, with the query, such as `/orders/1?tab=notes`. |
| `permissions` | The permissions the plugin was allowed that the person also has, each `own` or `all`. |
| `user` | The id of the person in nuevos. |
| `workspace` | The id of the workspace. |

The calls of the script:

```js
await app.fetch('/v1/knowledge/files');  // like fetch; only paths below /v1/
app.navigate('/orders/1');               // changes the address bar, so it can be shared
app.toast('Saved');                      // app.toast('Not saved', 'error')
const off = app.onChange((context) => {}); // language or address changed; returns a function that removes the listener
const { token, expires_at } = await app.token(); // the plugin token, for your own backend (section 6)
```

- `fetch(path, { method, body, headers, signal })` works like `fetch`, except:
  the path must resolve to a path below `/v1/` on the nuevos origin (anything
  else is refused); the method must be `GET`, `POST`, `PUT`, `PATCH` or
  `DELETE` (the default is `GET`); the body must be a string, an `ArrayBuffer`
  or a `Blob`; of `headers`, only `Content-Type` is sent. The returned
  `Response` streams its body. The interface sends the request with the
  sign-in of the person and the header `X-Nuevos-App: <plugin>`; the page
  cannot send that header itself or name another plugin. `signal` aborts the
  request.
- `navigate(path, { replace })` changes the address inside the page (at most
  2000 characters). It cannot lead out of the page.
- `toast(text, kind)` shows a message (`success` by default, or `error`), at
  most 200 characters, always under the name of the plugin.
- `onChange(listener)` calls the listener with the new context when the
  language or the address changes.
- `token()` resolves to `{ token, expires_at }`: a plugin token with only the
  read permissions of the plugin (section 6). A page writes through
  `app.fetch`, not with this token.

### What a page cannot do

The page runs in a frame without an origin (`sandbox` with scripts and forms
only, never same-origin). Therefore:

| Limit | Why |
| --- | --- |
| It cannot read the sign-in of nuevos, or the storage of nuevos, and it cannot use the browser storage or a sign-in of its own site. | It has no origin. To know who the person is, use a plugin token (section 6); to ask nuevos, use `app.fetch`. |
| It cannot call the API of nuevos directly. | Requests go only through the script, to paths below `/v1/`, and the interface adds the sign-in of the person and the name of the plugin. |
| A toast cannot speak for nuevos. | Toasts always carry the name of the plugin. |

## 5. Permissions

Declare what the plugin may do in nuevos in the namespace of `plugin.json`.
The page and the servers of the plugin share this one declaration:

```json
"permissions": { "knowledge:read": "all", "knowledge:write": "own" }
```

Allowed are `<module>:read` and `<module>:write`, each with range `own` or
`all`. Never allowed: any `<module>:manage`, any `*` name (`*:read`, `*:write`,
`*:manage`), and the modules `access`, `plugins` and `system` (in any verb).
A declaration with one forbidden name or range is skipped as a whole (listed as
skipped) and the plugin gets no permissions; the rest of the package works.

What `read` and `write` cover, per module (the permission in the API
documents, `openapi.json` and, for runs, `openapi.yaml`):

| Module | `read` covers | `write` covers |
| --- | --- | --- |
| `agents` | `GET /v1/agents/items`, `GET /v1/agents/items/{id}` | `PUT /v1/agents/items/{id}`, `DELETE /v1/agents/items/{id}` |
| `chat` | `GET /v1/chat/conversations`, `GET /v1/chat/conversations/{id}` | `POST /v1/chat/conversations`, `PATCH /v1/chat/conversations/{id}`, `DELETE /v1/chat/conversations/{id}`, `POST /v1/chat/conversations/{id}/versions`, `PUT /v1/chat/conversations/{id}/version` |
| `knowledge` | `GET /v1/knowledge/files`, `GET /v1/knowledge/files/{id}` | `PUT /v1/knowledge/files/{id}`, `DELETE /v1/knowledge/files/{id}` |
| `memory` | `GET /v1/memory/items`, `GET /v1/memory/settings` | `POST /v1/memory/items`, `PUT /v1/memory/items/{id}`, `DELETE /v1/memory/items/{id}`, `DELETE /v1/memory/items`, `PUT /v1/memory/settings` |
| `notices` | `GET /v1/notices/items` | `PUT /v1/notices/read`, `DELETE /v1/notices/items` |
| `runs` | `GET /v1/runs/options`, `GET /v1/runs/{id}`, `GET /v1/runs/{id}/events`, `GET /v1/runs/files/{file}` | `POST /v1/runs`, `POST /v1/runs/files`, `POST /v1/runs/{id}/input`, `POST /v1/runs/{id}/cancel`, `DELETE /v1/runs/{id}` |
| `schedules` | `GET /v1/schedules/tasks`, `GET /v1/schedules/tasks/{id}`, `GET /v1/schedules/tasks/{id}/starts` | `PUT /v1/schedules/tasks/{id}`, `DELETE /v1/schedules/tasks/{id}`, `POST /v1/schedules/tasks/{id}/start` |
| `usage` | `GET /v1/usage/summary` | Nothing: no operation is guarded by `usage:write` |

Ranges:

- `own`: only the items the person created, for an operation that can tell
  items apart. An operation that cannot tell items apart refuses `own`
  instead of guessing.
- `all`: every item of the workspace that the operation can reach.

Some items stay with the person they belong to, even with `all`:
conversations, schedules, runs, memory and notices of that person, and agents
created by that person (agents of plugins and the default agent are for the
workspace).

Who agrees: the owner of the workspace agrees to the declared permissions
once. For a plugin of the company, the operator agreed by installing it (the
folder in `plugins.dir` and the names in `plugins.allow`); no agreement in the
workspace is needed. No permission counts until it is agreed.

Every request can do only what both sides allow: no more than the plugin was
allowed, and no more than the person it acts for may do at that moment. Nuevos
checks both on every request, so taking a permission from the person, or
switching the plugin off, counts at once.

## 6. The plugin token

A plugin token is a short-lived JWT (signed with ES256, valid for five
minutes) that says for whom a plugin works right now. It has two uses: your
service or backend knows who is operating, and the holder can call back into
nuevos for that person, within the rights of section 5.

When a token is handed out:

| Receiver | How | Permissions in the token |
| --- | --- | --- |
| A server of the plugin | Declare `"token": true` in the namespace of that server in `mcp.json`. Nuevos sends the token in the header `X-Nuevos-Token` of every request to that server. A server that does not declare it gets no token. | See the table below. |
| The page of the plugin | `await app.token()` in the page; the page passes the token to its own backend. | Only the read permissions. |

Read and write in a token:

| Situation | Permissions |
| --- | --- |
| A server is called for a read-only tool (marked `readOnlyHint`) | Only the `read` permissions the plugin was allowed. |
| A server is called for a tool that changes something (not marked read-only) | The `read` and `write` permissions the plugin was allowed. |
| A page asks with `app.token()` | Only the `read` permissions. A page writes through `app.fetch`. |

Claims of a token (this example is a read token):

```json
{
  "iss": "https://nuevos.example.com",
  "aud": "https://expense.example.com",
  "sub": "u_8f3k2m",
  "name": "Zhang San",
  "email": "zhangsan@example.com",
  "idp": { "iss": "https://id.example.com", "sub": "1002345" },
  "workspace": "w_finance",
  "plugin": "expense",
  "permissions": { "knowledge:read": "all" },
  "iat": 1797552000,
  "exp": 1797552300,
  "jti": "t_5c1e9a"
}
```

| Claim | Meaning |
| --- | --- |
| `iss` | The address of the deployment: the operator setting `platform.url`. |
| `aud` | The origin (scheme and host, with the port when present) of the server or page the token was handed to. |
| `sub` | The person in nuevos. |
| `name`, `email` | The person as the sign-in service of the company describes them. Absent when there is no such person. |
| `idp` | `{ "iss", "sub" }`: the person at the sign-in service of the company, when known. |
| `workspace` | The id of the workspace. |
| `plugin` | The name of the plugin. |
| `permissions` | What the token may do in nuevos (see the table above), each `own` or `all`. |
| `iat`, `exp` | Issued at, and expires at (five minutes later). |
| `jti` | The id of this token. |

The JWT header carries `alg` `ES256`, `typ` `nuevos-plugin+jwt`, and the `kid`
of the signing key.

How to check a token, in this order:

1. Fetch the public keys from `GET /v1/plugins/keys` of the deployment (a JWK
   set) and cache them.
2. Verify the signature with ES256, the header `typ` must be
   `nuevos-plugin+jwt`, and `alg` must be `ES256`. When the `kid` is not among
   the cached keys, fetch the keys again; a `kid` that is still unknown is
   refused.
3. `iss` must equal the address of the deployment you connected to
   (`platform.url`).
4. `aud` must equal your own origin: the origin of your server, or of your
   page.
5. `exp` must not be in the past.
6. Then apply the authorization of your own system. A token proves who the
   person is; it does not replace your own decision about what that person
   may do in your system.

Without these checks, anyone could forge a person, or replay a token that was
meant for another plugin.

Check the token of every request, and use the one of the request at hand.
Nuevos sends a new token with each request, and an MCP session lives longer
than one request: the request that opens a session carries a read token, and
a later call of a tool that changes something carries one with the write
permissions. A server that keeps the token of the first request sees a
read-only token in every call, and its calls back to nuevos that change
something are refused. In the example, each tool reads the header of its
own call.

Calling back: send the same token as `Authorization: Bearer <token>` to
`/v1/...` of the deployment. Nuevos then acts for that person, with no more
than the plugin was allowed and no more than the person may do (section 5),
checked on every call. A read token is refused for a write operation. After
five minutes the token no longer counts.

What the operator must set: tokens are made only when the operator sets
`platform.url` (the address under which people reach the deployment, without a
trailing slash). Until it is set, no token is handed to a server or a page.

Privacy: `name` and `email` (and `idp.sub` when present) reach your service.
Ask for a token only in a server or page that needs to know the person. Hold
the token like a credential: anyone who holds it can call `/v1` for that
person within the rights above until it expires.

## 7. What stays the same over time

| Situation | Behaviour |
| --- | --- |
| An unknown field in our namespace | Ignored. The rest works. |
| A part of the package is wrong (a skill, a server, an agent, the page, the permissions) | That part is skipped and listed as skipped. The rest works. |
| A server that starts a program, hooks | Skipped and listed as skipped. The rest works. |
| A new ability of nuevos | It comes as a new field in our namespace. Existing fields keep their meaning, so the extension has no version number of its own. |
| An unsupported `$schema` in `plugin.json` | The whole package is refused; nothing is installed. |
| Another host reads the package | It ignores our namespace, as the standard requires, and uses the skills and servers. |
