# Nuevos

Nuevos is an agent runtime and document knowledge base written in Go. It runs
model loops with caller and server tools, stores every run step in PostgreSQL,
and serves a built web interface when configured.

It is one program, `./cmd/nuevos`, containing the engine and the modules under
`modules/`: `access` (people, workspaces, sign-in), `knowledge` (documents and
search), `agents`, `chat`, `schedules` (start agents at set times), `web`,
`sandbox` and `plugins` (see below). A module is on when the settings have a
section with its name (`"knowledge": {...}`).

## Requirements

- Go 1.27 to run from source, or Docker to build the image.
- Node.js 24, pnpm and Bun to build and test the web interface.
- PostgreSQL with pgvector (`vector` extension) for the `knowledge` module.
  Migrations run automatically at startup.

## Run locally

```sh
# PostgreSQL with pgvector.
docker run --rm -d --name nuevos-postgres -e POSTGRES_PASSWORD=postgres -p 127.0.0.1:5432:5432 pgvector/pgvector:pg17

export DATABASE_URL='postgres://postgres:postgres@127.0.0.1:5432/postgres?sslmode=disable'
export NUEVOS_SECRET_KEYS="k1:$(openssl rand -base64 32)"   # keep it: without it the secrets are lost

# Secrets come from the standard input, never from the command line.
echo local-key | go run ./cmd/nuevos secret set platform api_key
echo sk-...    | go run ./cmd/nuevos secret set runs openai

# Minimal settings with one model.
echo '{"runs": {"models": {"gpt": {"base_url": "https://api.openai.com/v1", "api_key_secret": "openai", "model": "gpt-4.1-mini"}}}}' |
  go run ./cmd/nuevos settings set -

# Serve; `go run ./cmd/nuevos migrate` only updates the database and exits.
go run ./cmd/nuevos
```

`settings.example.json` shows every setting.

## Tool round trip with streaming

The engine runs no caller tools itself. When the model calls one, the run waits
and the client supplies the result. Tools of module toolsets run inside Nuevos.

```sh
# 1. Leave this streaming run open. The first event is `run` with the run id;
#    later events include the assistant tool call and status waiting.
curl -sN -X POST http://127.0.0.1:3011/v1/runs \
  -H "Authorization: Bearer local-key" -H "X-Tenant-ID: demo" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt","stream":true,"messages":[{"role":"user","content":"What does a widget cost?"}],"tools":[{"name":"item_price","description":"Look up an item price","parameters":{"type":"object","properties":{"item":{"type":"string"}},"required":["item"]}}]}'

# 2. In another terminal, send the tool result using the run id and call id
#    from step 1. The first stream then prints the answer and status completed.
curl -sS -X POST http://127.0.0.1:3011/v1/runs/$RUN_ID/input \
  -H "Authorization: Bearer local-key" -H "X-Tenant-ID: demo" \
  -H "Content-Type: application/json" \
  -d '{"tool_results":[{"call_id":"'$CALL_ID'","content":"{\"price\":19.99}"}]}'

# If a stream closes early, reconnect with the last stored event id:
curl -sN http://127.0.0.1:3011/v1/runs/$RUN_ID/events \
  -H "Authorization: Bearer local-key" -H "X-Tenant-ID: demo" \
  -H "Last-Event-ID: $LAST_ID"
```

Tools of module toolsets are requested under `toolsets`: the `knowledge` toolset
takes `{"collections":["docs"]}`, or `{}` for everything, and offers `knowledge__search` and
`knowledge__read` (see `modules/knowledge/internal/tools`). Tools
are named `<name>__<tool>` as the model sees them. List tools that a
person must decide on in `approve_tools`; the run waits with
`pending_approvals` until `input` receives
`{"approvals":[{"call_id":"...","approved":true}]}`.

A message sent to `input` while the run works is kept and reaches the model
before its next step. `"from":{"run":"...","after":7}` begins a new run with the
history of another one, which is how an answer is written again or a message
changed. Files are uploaded to `/v1/runs/files` and named in a message. See
`openapi.yaml` for all of it.

## Configuration

The settings are in the database, one JSON section for the program
(`platform`), one for the engine (`runs`) and one for each module that is on.
A setting never holds a secret; a field ending in `_secret` (and
`access.login.secret`) names a secret of the same section, which is stored
encrypted with `NUEVOS_SECRET_KEYS`.

```sh
nuevos settings get [section]          # print the settings
nuevos settings set <file|->           # save the sections of a JSON object
nuevos settings unset <section>...     # switch modules off; their data stays
nuevos secret list                     # section, name and time; never a value
nuevos secret set <section> <name>     # value from the standard input
nuevos secret unset <section> <name>
```

`settings set` and `unset` build the whole program with the result and save
nothing when that fails, so what was saved also starts. Every running
instance switches to a change of settings or secrets within seconds: it builds
anew, sends new requests there, and lets the previous build finish its work as
on a normal shutdown. When the new build fails, the instance keeps the previous
one and logs why. With Docker, run the commands with the same image and
environment: `docker run --rm -i -e DATABASE_URL -e NUEVOS_SECRET_KEYS <image> settings set - < settings.json`.

| Environment variable | Default | Meaning |
| --- | --- | --- |
| `DATABASE_URL` | required | PostgreSQL connection string. |
| `NUEVOS_SECRET_KEYS` | empty | Keys that encrypt stored secrets: `name:<base64 of 32 bytes>,...`. The first key encrypts, the others also decrypt. Rotation: add the new key behind the old one and release; move it to the front and release; remove the old one and release. Generate one with `openssl rand -base64 32`. Required once a secret is stored, which every working setup has. Keep it apart from the database and its backups. |
| `NUEVOS_LISTEN` | `127.0.0.1:3011` | Listen address. |
| `NUEVOS_WEB` | empty | Directory with the built web interface; empty serves only the API. |
| `NUEVOS_INTERNAL_URL` | empty | Address under which other instances reach this one, such as `http://10.0.0.5:3011`. Each instance has its own. With it a client receives streamed text from whichever instance it is connected to; without it it gets only finished steps. |

| Setting | Default | Meaning |
| --- | --- | --- |
| secret `platform` / `api_key` | required | Bearer key for trusted backends calling `/v1`; the instances use it among themselves too. |
| `platform.allow_networks` | none | Networks such as `["10.1.0.0/16", "192.168.7.5/32"]` that agents may read web pages from and people may import plugins from, on every port. Without it only public addresses. |
| `runs.default_model` | first by name | Model of a run that names none. |
| `runs.models.<name>.protocol` | `openai-chat` | `openai-chat`, `openai-responses` or `anthropic`. |
| `runs.models.<name>.base_url`, `api_key_secret` | required | Provider base URL; secret of `runs` holding its API key. |
| `runs.models.<name>.model` | entry name | Provider model name. |
| `runs.models.<name>.images` | `false` | The model understands pictures. |
| `runs.models.<name>.context_window` | | Input limit in tokens. At 80% older messages are replaced by a summary; without it history is never shortened. |
| `runs.models.<name>.max_output_tokens` | | Output cap per model call (`anthropic`: 8192 when not set). |
| `web.search.provider` | required | `searxng` (with `base_url`; the instance must allow the format `json`) or `tavily` (with `api_key_secret`). |
| `sandbox.url`, `key_secret` | required | Address of an [Onlyboxes](https://github.com/coolfan1024/onlyboxes) console, and the secret of `sandbox` with its JIT signing key. Give its workers a network without a way out. |
| `plugins.dir`, `allow` | | A folder with one folder for each plugin of the company, and for each of these plugins the workspace IDs that may use it, or `["*"]`. |
| `knowledge.embedding.base_url`, `api_key_secret`, `model` | required when `knowledge` is on | OpenAI-compatible embedding endpoint (1024 dimensions), secret of `knowledge` holding its API key, model. |
| `access.login.issuer`, `client_id`, `secret`, `url` | | OpenID Connect sign-in; see below. |
| `access`, `knowledge`, `schedules`, `plugins`, … | off | A section with the module's name turns the module on. `knowledge` needs `embedding`, `access` may have `login`, and `{}` is enough for the others. |

## Sign-in and permissions

Add a `login` object to `access` to sign people in with OpenID Connect:

```json
"access": {
  "login": {"issuer": "https://id.example.com", "client_id": "nuevos", "secret": "oidc", "url": "https://nuevos.example.com"}
}
```

and save the client secret with `nuevos secret set access oidc`.

The redirect URI is `<url>/v1/access/callback`; `GET /v1/access/login?to=/path`
starts sign-in and the provider decides who may sign in. On first sign-in a
person gets a workspace of their own and is its owner.

Without `login`, only backends with the API key can call `/v1`. They send
`Authorization: Bearer <key>`, `X-Tenant-ID`, optionally `X-Subject-ID` to act
for a person with that person's rights, and optionally `X-Limit` with JSON such
as `{"knowledge:read":"all"}`; `X-Limit` only narrows the rights already held.

Permissions are `<module>:read`, `<module>:write` and `<module>:manage`, each
with range `own` or `all`; `*:read`, `*:write` and `*:manage` apply to every
module. Conversations and schedules are private to the person who started
them, even with range `all`. A module checks its permission before a handler
runs and answers 403 `forbidden` or `not_a_member`.

## Schedules

`PUT /v1/schedules/tasks/<id>`, with an id of your own, creates or changes a
schedule. `request` is the body of `POST /v1/runs`:

```json
{"name": "Daily summary", "cron": "0 9 * * *", "timezone": "Asia/Shanghai", "active": true,
 "request": {"model": "gpt-4.1-mini", "messages": [{"role": "user", "content": "Summarize what is new."}]}}
```

Every start is a run of the person who owns the schedule, with the rights that
person has at that moment. Starts missed while the service was down are made up
for once.

## Plugins

A plugin is a folder in the open format [Agent Plugins](https://agent-plugins.org).
The folders that Claude Code (`.claude-plugin/`) and Codex (`.codex-plugin/`)
use work too. Workspaces install plugins from a zip file or an address; those of
the company are in `plugins.dir`, and `plugins.allow` names the workspaces that
get each of them, or `*`.

| In the package | Here |
| --- | --- |
| `skills/<name>/SKILL.md`, `commands/*.md` | Skills: agents read them when a task fits. The files are in the sandbox below `/plugins/<plugin>/`. |
| `mcp.json`, `.mcp.json` with a remote server | Tools of that server. Every person signs in for themselves. |
| `agents/*.md` of Claude Code, `io.github.mariojames.nuevos/agents/*.md` in the open format | Agents that people can talk to. |
| `extensions["io.github.mariojames.nuevos"].app` in `plugin.json` | A web page in a sandbox: `{"url", "icon", "area", "permissions"}`. |
| Servers that start a program, hooks and anything else | Ignored, and listed as such. |

Values in headers and addresses are written `${KEY}`. People fill them in; for a
plugin of the company they come from the secret `<plugin>/<KEY>` of the section
`plugins` when it is set (`nuevos secret set plugins docs/TOKEN`). When an update moves a service to another address, what
people saved for the plugin is deleted, and they connect again.

A run keeps the tools that it started with, so a plugin that is installed or
connected later counts in new conversations. An agent can be limited to some
plugins; this covers their skills and tools, while the sandbox has the files of
every plugin of the workspace.

A request with the header `X-Nuevos-App: <plugin>` can do only what both the
person and the app may do. An app may not have a `manage` permission.

## Several instances

Run as many instances as you like against one database, behind any load
balancer; every instance can answer every request. A run belongs to one
instance at a time. If that instance crashes, another takes the run over after
about 15 seconds and continues from the last stored step. On a normal shutdown
runs get 20 seconds to finish; the rest are released for another instance.

A model call cut off is made again. A server tool call cut off is repeated only
if the tool is marked repeatable, or its server marks it read-only or
idempotent; for other tools the model is told the outcome is unknown.

Set `NUEVOS_INTERNAL_URL` to the address other instances use to reach this one
to forward live `delta` text to clients on any instance. Without it such a
client still receives every stored event in order, but no live text.

## Web interface

```sh
pnpm install
go run ./cmd/pack -o dist                      # dist/nuevos and dist/web
NUEVOS_WEB=dist/web ./dist/nuevos
go run ./cmd/pack -o dist -theme colours.css   # with the colours of one deployment
```

`colours.css` sets `--lobe-*` variables of `@lobehub/ui` for `:root` and
`[data-theme='dark']`. It is loaded last and is not part of this repository.

A module adds to the interface with `modules/<name>/ui/ui.json` and
`ui/locales/<language>.json`; only packed modules get into the build.

- `pages`: `view` (a file), `path` below `/<name>`, `area` (`app` or
  `settings`), `needs` (a permission such as `read`) and `menu`. `side` names a
  file that replaces the sidebar while the page is open; `whole` removes the
  padding.
- `slots`: pieces for places that others open. The sidebar is one of them:
  `{"into": "system.sidebar", "title": "recent", "view": "Recent"}`.
- `opens`: places that this module opens, with their `shape` and `props`.
- `entries`: a file that finds menu entries at run time.

A module imports only from `@nuevos/ui` and public packages, never from another
module. After a change to the API or to a declaration run `pnpm types`.

## Add a module

Each module lives in `modules/<name>/`. It imports only `module/`, `server/`,
`platform/` and its own `internal/` packages, never another module, and uses
only tables of its own schema `<name>`. `TestLayout` checks this.

A minimal module with its own table has five files:

1. `modules/<name>/module.json` — manifest with `requires`, `publishes` and
   `receives` (facts of other modules as `module.fact`); may be `{}`.
2. `modules/<name>/<name>.go` — `package <name>` with
   `Open(context.Context, module.Deps) (module.Parts, error)`, wiring parts from
   `internal/`.
3. `modules/<name>/internal/store/schema.sql` — the desired schema.
4. `modules/<name>/internal/store/store.go` — embeds `migrations/*.sql` as
   `Migrations`, as in `modules/access`.
5. `modules/<name>/internal/store/migrations/<version>_init.sql` — generated
   from `schema.sql` with `scripts/migrate-diff.sh` (plus generated `atlas.sum`).

`Open` receives `module.Deps`:

- `DB` (shared PostgreSQL pool) and `Migrate` (apply the module's migrations).
- `API`: `*server.Group` at `/v1/<name>`. `server.Handle` registers an operation
  with permission `read`, `write` or `manage`; return `*server.Error`
  (`server.Invalid`, `NotFound`, `Conflict`, `Fail`) for the caller. Any other
  error is logged and becomes a 500.
- `Config`: the module's configuration section, decoded strictly.
- `Publish` and `Enqueue`: record a declared fact or background work in the
  same transaction as the change.
- `Secrets`: encrypt, read and delete values under the module's name.
- `Offers`: offer a service or find another module's implementation through
  an interface, without importing the other module.

It returns `module.Parts`: `Tools` (a `module.Toolset`, tools offered as
`<name>__<tool>` with `Needs`, `Owned`, `Repeatable`), `Work` (background work
and handlers for received facts, retried after errors and crashes) and `Close`.

After adding or removing a module, update the list and enable it with a
section of the same name in the settings:

```sh
go run ./cmd/pack
go run ./cmd/pack -o dist -modules access,knowledge
```

The first command writes `cmd/nuevos/modules_gen.go` (do not edit it by hand);
the second builds a program with only the listed modules into `dist/nuevos`.
`settings.example.json` has a section for every module.

## Development and tests

Tests use real PostgreSQL. Each test creates and drops its own database; do not
point `NUEVOS_TEST_DATABASE_URL` at a database you care about.

```sh
export NUEVOS_TEST_DATABASE_URL='postgres://postgres:postgres@127.0.0.1:5432/postgres?sslmode=disable'
go test ./...
go vet ./...

# Web interface
pnpm test
bun check -p tsconfig.json
```

After editing `modules/<name>/internal/store/schema.sql` or
`engine/internal/store/schema.sql`, generate a migration; never write migration
SQL by hand, and do not change migrations that were already applied. Create an
empty scratch database once (`docker exec nuevos-postgres createdb -U postgres atlas`);
Atlas clears it:

```sh
ATLAS_DEV_URL='postgres://postgres:postgres@127.0.0.1:5432/atlas?sslmode=disable' \
  scripts/migrate-diff.sh modules/<name> <semantic_name>
ATLAS_DEV_URL='postgres://postgres:postgres@127.0.0.1:5432/atlas?sslmode=disable' \
  scripts/migrate-diff.sh engine <semantic_name>
```

## API documents

- `openapi.yaml` documents the engine (`/health` and `/v1/runs`). Validate it
  with `pnpm dlx --package=@redocly/cli@latest redocly lint openapi.yaml`.
- `openapi.json` is generated from the mounted modules and `/v1/system/me`.
  Regenerate it with
  `NUEVOS_TEST_DATABASE_URL='...' UPDATE=1 go test ./cmd/nuevos -run TestDocument`.

See [LICENSE](LICENSE) for the upstream license and attribution.
