# Nuevos

Nuevos is a standalone Node.js service for running agents and retrieving knowledge from documents. The pnpm workspace contains the Hono server, agent and model runtimes, tool execution, document loaders, and PostgreSQL storage.

## Run locally

Use Node.js 22 or later and the pnpm version pinned in `package.json`.

```sh
pnpm install --frozen-lockfile
pnpm build
AGENT_EXEC_API_KEY=local-exec-token AGENT_GATEWAY_SERVICE_TOKEN=local-service-token node apps/server/dist/standalone.js
```

The listener defaults to `localhost:3011`. Set `HONO_HOST`, `HONO_PORT`, and `APP_URL` for a different deployment. Configure a model provider using its environment variables, for example `OPENAI_API_KEY` and optionally `OPENAI_PROXY_URL`.

## HTTP endpoints

| Method and path | Access and behavior |
| --- | --- |
| `GET /health`, `GET /api/agent/run`, `GET /api/rag/health` | Public health checks |
| `POST /api/agent` | Execution key or signed QStash request. Takes `userId` plus `prompt` or `messages`. Set `sync: true` to wait for the result. |
| `POST /api/agent/run` | Signed callback to run an operation step |
| `POST /api/agent/tool-result`, `POST /api/agent/finalize-abandoned` | Service token for operation callbacks |
| `POST /api/rag/chunk` | Service token. Takes `filename`, `content`, and optional `fileType` and `encoding`. |
| `POST /api/rag/ingest` | Service token. Takes `userId`, `fileId`, optional `workspaceId` and `embed`. |
| `POST /api/rag/search` | Service token. Takes `userId`, `query`, and the `fileIds` or `knowledgeIds` to search. |
| `POST /api/rag/read` | Service token. Takes `userId` and document or file `ids`. |

Send tokens as `Authorization: Bearer <token>`. The keys authenticate trusted backend callers. Those callers supply the user and workspace scope and must validate it before forwarding requests.

### PostgreSQL and object storage

Agent execution and direct text chunking can run with in-memory operation state. To enable database-backed RAG, provision PostgreSQL with pgvector and set `DATABASE_URL` and `KEY_VAULTS_SECRET`. Apply the initial schema to a dedicated Nuevos database.

```sh
pnpm exec drizzle-kit migrate
```

Files used by ingestion or uncached reads must exist in the database and the configured S3-compatible bucket. Vector operations require credentials for the configured embedding provider. Embedded files use 1,024-dimensional vectors.

For QStash workers, set `AGENT_RUNTIME_MODE=queue`, a shared `REDIS_URL`, the public callback base URL in `APP_URL`, and the QStash token and signing keys shown in `.env.example`.

### Outbound requests

Set `SSRF_ALLOW_PRIVATE_IP_ADDRESS=0` to block private IP addresses in user-configured model endpoints. `SSRF_ALLOW_IP_ADDRESS_LIST` accepts comma-separated addresses and CIDR ranges. Operator-configured provider proxies are trusted.

## Verification

```sh
bun check
pnpm test
```

See [LICENSE](LICENSE) for the upstream license and attribution.
