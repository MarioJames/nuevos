# Nuevos

Nuevos is an agent runtime and document knowledge base written in Go. It runs
model loops with caller and server tools, stores every run step in PostgreSQL,
and serves a built web interface when configured.

It is one program, `./cmd/nuevos`, containing the engine and the modules under
`modules/`: `access` (people, workspaces, sign-in), `knowledge` (documents and
search), `agents`, `chat`, `schedules` (start agents at set times), `web`,
`sandbox`, `devices` (pair a person's computer) and `plugins` (see below). A
module is on when the settings have a section with its name (`"knowledge": {...}`).
The model layer is in `platform/llm`, and the providers that come with the
program are under `models/` (see [docs/models.md](docs/models.md)).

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

# Minimal settings with one model. A known model needs only its key; this one
# has no card, so it names URL and model too (see docs/models.md).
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
person must decide on in `approve_tools`. A call that needs approval does
not hold up the other calls in the same answer: it gets a waiting result
and the model continues. The decision is sent later with `input` as
`{"approvals":[{"call_id":"...","approved":true}]}` and reaches the model
as a `notice`. When an answer has only calls that need approval, the run
waits in place with `pending_approvals`, as before.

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
encrypted with `NUEVOS_SECRET_KEYS`. A model under `runs.models` that is
known needs only its key: its model card fills in the rest. See
[docs/models.md](docs/models.md).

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

| Setting | Default | Meaning |
| --- | --- | --- |
| secret `platform` / `api_key` | required | Bearer key for trusted backends calling `/v1`. |
| `platform.allow_networks` | none | Networks such as `["10.1.0.0/16", "192.168.7.5/32"]` that agents may read web pages from and people may import plugins from, on every port. Without it only public addresses. |
| `platform.url` | empty | Address under which people reach this deployment, such as `https://nuevos.example.com`, without a trailing slash. Plugin tokens are off until it is set; the token issuer is this address. |
| `runs.default_model` | first by name | Model of a run that names none. |
| `runs.small_model` | the default model | Model for titles and history summaries. Short requests to it are not runs: nothing is stored or counted. A history summary instead uses the run's own model when this is empty. |
| `runs.models.<name>.protocol` | `openai-chat` | A registered protocol name: `openai-chat`, `openai-responses`, `anthropic` or a provider's own name. An unknown one is refused with the list of names. |
| `runs.models.<name>.base_url`, `api_key_secret` | `base_url`: required without a card; `api_key_secret`: required | Provider base URL; secret of `runs` holding its API key. |
| `runs.models.<name>.model` | entry name | Provider model name; it also finds the model card. |
| `runs.models.<name>.images` | `false` | The model understands pictures. |
| `runs.models.<name>.context_window` | | Input limit in tokens. At 80% (or at `compact_at`) older messages are replaced by a summary; without it history is never shortened. |
| `runs.models.<name>.compact_at` | 80% of `context_window` | Estimated prompt size in tokens above which older messages are replaced by a summary. For a model whose price rises above a prompt size, set this below that size. |
| `runs.models.<name>.max_output_tokens` | | Output cap per model call (`anthropic`: 8192 when not set). |
| `runs.models.<name>.max_concurrent` | `0` (no limit) | Requests in flight to this model in one server process; further model calls wait their turn. With several server processes the counts add up, so divide a provider limit by the number of processes. |
| `runs.models.<name>.thinking` | | `adaptive` or `off`; the plain `openai-chat` and `openai-responses` formats refuse it. |
| `runs.models.<name>.extra` | | Members added to every request body for this model, such as `{"enable_thinking": false}`. A member the protocol writes itself is refused. |
| `runs.models.<name>.effort` | | How hard the model should think (`minimal`, `low`, `medium`, `high`, `xhigh` or `max`). A run request may name its own `effort`, which replaces this model's for that run only and is kept with the run, so another instance that takes the run over sends the same effort. |
| `web.search.provider` | required | `searxng` (with `base_url`; the instance must allow the format `json`) or `tavily` (with `api_key_secret`). |
| `sandbox.url`, `key_secret` | required | Address of an [Onlyboxes](https://github.com/coolfan1024/onlyboxes) console, and the secret of `sandbox` with its JIT signing key. Give its workers a network without a way out. |
| `plugins.dir`, `allow` | | A folder with one folder for each plugin of the company, and for each of these plugins the workspace IDs that may use it, or `["*"]`. |
| `knowledge.embedding.base_url`, `api_key_secret`, `model` | required when `knowledge` is on | OpenAI-compatible embedding endpoint (1024 dimensions), secret of `knowledge` holding its API key, model. |
| `access.company` | 「公司」 | Name of the company, shown on the account page and kept on its workspace. |
| `access.owners` | none | E-mail addresses of the company's owners, compared without regard to case. Owners may do everything; sign-in needs no special account. |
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
starts sign-in and the provider decides who may sign in.

One deployment is one company, and its data belongs to the company: there is
one workspace for everybody. The first person to sign in creates it (with the
`access.company` name, 「公司」 when the setting is empty); everybody who
signs in after that joins it. Setting `access.company` renames that
workspace. Workspaces from before this model (one per person) stay in the
database with their data, but nobody signs in to them any more: a session or
a backend call that names another workspace is refused with 403
`not_a_member`, and the person signs in again and lands in the company.

Who is an owner comes from the settings, not from sign-in: a person whose
e-mail address is in `access.owners` (compared without regard to case) may
do everything (`*:read`, `*:write` and `*:manage`, all with range `all`).
Everybody else is a member: they may read everything (`*:read` with range
`all`), change only what they made (`*:write` with range `own`), manage
nothing, and see only their own usage (`usage:read` with range `own`). A
change of `access.owners` counts at once, without a new sign-in.
Conversations and schedules stay private to the person who started them,
even for owners.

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

A plugin is a package in the open format [Agent Plugins](https://agent-plugins.org);
the folders of Claude Code (`.claude-plugin/`) and Codex (`.codex-plugin/`) work
too. The specification for companies that write a plugin — package layout and
limits, skills, servers and sign-in, the page, permissions and the plugin
token — is in [docs/plugins.md](docs/plugins.md).

Workspaces install plugins from a zip file or an `https` address. The plugins
of the company are folders in `plugins.dir`; `plugins.allow` names the
workspaces that get each of them, or `*`. Values in server addresses and
headers are written `${KEY}`; people fill them in for themselves, and for a
plugin of the company they can come from the secret `<plugin>/<KEY>` of the
`plugins` section instead (`nuevos secret set plugins docs/TOKEN`). When an
update moves a server to another address, what people saved for the plugin is
deleted, and they connect again.

A conversation keeps the tools it started with, so a plugin that is installed
or connected later counts in new conversations. An agent can be limited to
some plugins; this covers their skills and tools, and the sandbox then has
only the files of the plugins that the conversation may use. A request may do
only what both the plugin was allowed and the person may do; `platform.url`
must be set for plugin tokens (see the settings table above).

## Sandbox

The sandbox image is built from `modules/sandbox/image/Dockerfile`, on
`coolfan1024/onlyboxes-runtime:default`. The sandbox tool text in
`modules/sandbox/internal/tools/tools.go` describes what that image contains.
To use a built image, set `WORKER_TERMINAL_EXEC_DOCKER_IMAGE` in the
Onlyboxes docker worker's environment to its name, for example
`nuevos-sandbox:bench` after
`docker build -t nuevos-sandbox:bench modules/sandbox/image`.

## Devices

A person can pair their own computer: a signed-in person asks for a pairing
code (`POST /v1/devices/pairings`), which is valid for ten minutes and one use,
and runs the command it answers with on that computer. The client program
connects out to Nuevos and keeps an event stream open; Nuevos never connects
to it. Listing, renaming and removing devices is under `/v1/devices/items`,
always for the signed-in person only, even with range `all`. A device counts
as online while it was seen in the last 45 seconds.

Runs of a person get the `devices__list`, `devices__run`, `devices__read`,
`devices__write` and `devices__edit` tools, to work with files and commands on
a paired computer of that person. A call is sent over the open stream of the
device and the run waits for its result; a device that does not answer in time
is reported to the run. Removing a device ends open calls with an error and
stops its token at once. Pairing needs `platform.url` to be set.

To install the client on the computer to pair, open the settings page
「设备」 and choose 「连接设备」: it offers a download for that system (with
the other systems listed as well) and then shows the command to run in a
terminal. After downloading on Linux or macOS, make the file executable and
run the command it shows:

```sh
chmod +x nuevos-device
nuevos-device connect --server <url> --code <code>
```

On macOS the downloaded file is quarantined and will not run until the
quarantine attribute is removed:

```sh
xattr -d com.apple.quarantine nuevos-device
```

Windows downloads end in `.exe` and need neither step. `cmd/pack` builds the
downloads for linux/amd64, linux/arm64, darwin/amd64, darwin/arm64,
windows/amd64 and windows/arm64 into `web/downloads/` next to the web
interface (pass `-devices=false` to skip them).

## Several instances

Run as many instances as you like against one database, behind any load
balancer; every instance can answer every request. A run belongs to one
instance at a time. If that instance crashes, another takes the run over after
about 15 seconds and continues from the last stored step. On a normal shutdown
runs get 20 seconds to finish; the rest are released for another instance.

A model call cut off is made again. A server tool call cut off is repeated only
if the tool is marked repeatable, or its server marks it read-only or
idempotent; for other tools the model is told the outcome is unknown.

Streamed `delta` text reaches a client on any instance: the instance that works
on a run sends it through PostgreSQL (`NOTIFY` on the channel `nuevos_runs`,
about ten notes a second per streaming run), and every instance listens. The
instances never connect to each other. Each instance keeps connections that
listen, for this, for page updates (below) and for changes of the settings;
they must reach PostgreSQL directly, not through a pooler in transaction mode
such as PgBouncer.

## Page updates

Open pages learn about changes without asking again and again. A module that
changes something of a person sends a signal in the same transaction
(`NOTIFY` on the channel `nuevos_signals`, sent only when the transaction
commits). Every instance listens and passes it to the pages of that person
through `GET /v1/system/events`, a stream of server-sent events:

```
retry: 3000

event: ready
data: {}

event: changed
data: {"module":"notices"}
```

A signal says only which module changed; the page then reads it through the
usual API, with the usual permissions. The stream ends when the instance stops
listening, when its settings change, or when the page reads too slowly; the
page connects again and, on `ready`, reads everything once, so nothing is
lost for long. It needs a signed-in person: 401 without sign-in, 403 for the
backend key. A comment line every 15 seconds keeps proxies from closing it.

Each open page holds one of these streams. Browsers allow only six HTTP/1.1
connections per site, so serve the site to browsers over HTTP/2 (any TLS proxy
does; it may talk HTTP/1.1 to nuevos) and do not let the proxy buffer
`text/event-stream` responses (nuevos sends `X-Accel-Buffering: no` for nginx).

## Web interface

```sh
pnpm install
go run ./cmd/pack -o dist                      # dist/nuevos, dist/web and the device downloads in dist/web/downloads
NUEVOS_WEB=dist/web ./dist/nuevos
go run ./cmd/pack -o dist -theme colours.css   # with the colours of one deployment
```

Pass `-devices=false` to skip the device downloads in `dist/web/downloads`.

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
only tables of its own schema `<name>`. `TestLayout` checks this. A module can
also be added from outside this repository; see
[External modules](docs/external-modules.md).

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
- `Signal`: tell a person's open pages, in the same transaction as the
  change, that something of this module changed for them, so that they read it
  again (see Page updates). The web interface subscribes with
  `useSignal('<name>', fn)` from `@nuevos/ui`.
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
