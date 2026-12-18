-- +goose Up
-- modify "calls" table
ALTER TABLE "devices"."calls" ADD COLUMN "cancelled_at" timestamptz NULL;
-- create "agent_decisions" table
CREATE TABLE "devices"."agent_decisions" ("tenant" text NOT NULL, "call_id" text NOT NULL, "request" text NOT NULL, "allow" boolean NOT NULL, "created_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("tenant", "call_id", "request"));
-- create "agent_events" table
CREATE TABLE "devices"."agent_events" ("tenant" text NOT NULL, "call_id" text NOT NULL, "seq" bigint NOT NULL, "type" text NOT NULL, "data" jsonb NOT NULL, "created_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("tenant", "call_id", "seq"));

-- +goose Down
-- reverse: create "agent_events" table
DROP TABLE "devices"."agent_events";
-- reverse: create "agent_decisions" table
DROP TABLE "devices"."agent_decisions";
-- reverse: modify "calls" table
ALTER TABLE "devices"."calls" DROP COLUMN "cancelled_at";
