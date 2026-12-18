# Expense plugin example

A small but complete third-party plugin that a company can copy. It submits
expenses, lists them, shows a page in the interface, and calls back to nuevos
for the person it works for. Expenses are kept in memory only.

## What it shows

| Part | Where | What it does |
| --- | --- | --- |
| Plugin manifest | `plugin/plugin.json` | Name `expense`, and the nuevos extension: the `knowledge:read` and `knowledge:write` permissions the plugin asks for (for its page and its server alike), and the page address with its icon. |
| Remote server | `plugin/mcp.json` | One streamable HTTP server, `expense`, with `"token": true`: nuevos sends it a plugin token of the person in the `X-Nuevos-Token` header of every request. |
| Skill | `plugin/skills/submit-expense/SKILL.md` | When a person wants to claim an expense: ask for what is missing, look at the existing expenses with the tool, submit with the tool, and report the number. |
| Agent | `plugin/io.github.mariojames.nuevos/agents/finance-helper.md` | A helper that people can talk to instead of giving the instructions every time. |
| Service | `service/main.go` | One Go program. It checks plugin tokens (ES256, the nuevos type, signed by a key from `GET /v1/plugins/keys`, issued for its own origin, not expired), serves the two MCP tools, calls `/v1/knowledge/files` back with the token of the call, and serves the page and its API. |
| Page | `service/page.html` | Runs in a frame without an origin. It connects with `nuevos-app.js`, shows the workspace and language, asks for a token with `app.token()`, and sends it to its own `/api/me` and `/api/expenses`. A button reads the knowledge files through `app.fetch`. |

Two details are worth copying as they are:

- `submit_expense` does not refuse a call. It records, with the expense,
  whether the token of the call held any permission ending in `:write`, and
  returns that as `"write_token"`. A page token is read-only and a token made
  for a tool that changes something holds the write permissions, so the field
  shows which kind of call it was.
- `submit_expense` also changes something in nuevos: it saves the receipt in
  the knowledge base with `PUT /v1/knowledge/files/<id>` and the token of the
  call, and returns the answer as `"receipt_status"` (202 when nuevos took
  it). This works because the tool is not marked read-only, so its token
  holds `knowledge:write`; the same request with the token of a read-only
  tool or of the page is refused.
- `list_expenses` calls back: `GET /v1/knowledge/files` with
  `Authorization: Bearer <the token of the call>`, and reports how many files
  the person could see, or the status when nuevos refuses.

## Run it against a local nuevos

The addresses below use `http://127.0.0.1:46321` for your local nuevos and
`http://127.0.0.1:46390` for this service (the defaults of the flags). Change
them to the addresses you actually use; everywhere matters: the operator
settings, the flags, and the two urls in `plugin/plugin.json` and
`plugin/mcp.json` must name the same origins.

1. As the operator, make tokens possible and let a local address be reached.
   `platform.url` is the address people open nuevos at, and becomes the
   issuer of every plugin token; `platform.allow_networks` with
   `127.0.0.0/8` allows the local service address:

   ```json
   {"platform": {
     "url": "http://127.0.0.1:46321",
     "allow_networks": ["127.0.0.0/8"]
   }}
   ```

   Save it with `nuevos settings set <file>`.

2. Start the service (from the root of this repository):

   ```sh
   go run ./docs/examples/expense/service \
     -listen 127.0.0.1:46390 \
     -self http://127.0.0.1:46390 \
     -nuevos http://127.0.0.1:46321
   ```

   The flags have these defaults, so plain
   `go run ./docs/examples/expense/service` is the same.

3. Zip the contents of `plugin/` (the manifest at the root of the zip) and
   install the zip in a workspace, from the plugins page:

   ```sh
   cd docs/examples/expense/plugin
   zip -r ../expense-plugin.zip .
   ```

4. Agree to the permissions the plugin asks for (see all knowledge files,
   change the person's own),
   and connect the `expense` server. Connecting signs the service in as the
   person, so its tools act for them.

5. Ask the `finance-helper` agent (or any agent, the skill travels with the
   plugin): “帮我报销 12.5 元打车费，理由是去客户现场。” The agent lists
   the existing expenses first, submits, and reports the number.

6. Open the **费用报销** page from the interface. It shows who is signed in,
   that person's expenses, and — behind the button — how many files the
   knowledge base holds for them.

## For a real deployment

Change the addresses to the public ones, nothing else has to change:

- `plugin/plugin.json`: `app.url` to `https://<your-origin>/page`.
- `plugin/mcp.json`: the server `url` to `https://<your-origin>/mcp`.
- Start the service with `-self https://<your-origin>` (the origin tokens are
  made for) and `-nuevos` set to the public `platform.url`, behind your usual
  HTTPS proxy. `http` is accepted only for localhost by the plugin reader.
- `platform.allow_networks` no longer needs `127.0.0.0/8` then.

And for production, replace the in-memory list in `service/main.go` with
storage (expenses are per person, keyed by the `sub` of the token), and keep
the token check: one function, used for the MCP server and for
`/api/me`/`/api/expenses` alike.

## Tests

```sh
go test -race ./docs/examples/...
```

The service tests start the service against a fake nuevos with its own key
pair: bad tokens (wrong audience, issuer, expiry, type, or signing key) are
refused, and a good one lists and submits through a real MCP client and
through `/api/me`.
