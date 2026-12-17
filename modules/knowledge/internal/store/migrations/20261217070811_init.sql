-- +goose Up
-- Add new schema named "knowledge"
CREATE SCHEMA "knowledge";
-- create "documents" table
CREATE TABLE "knowledge"."documents" ("tenant" text NOT NULL, "id" text NOT NULL, "collection" text NOT NULL, "title" text NOT NULL, "updated_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("tenant", "id"));
-- create index "documents_collection_idx" to table: "documents"
CREATE INDEX "documents_collection_idx" ON "knowledge"."documents" ("tenant", "collection");
-- create "files" table
CREATE TABLE "knowledge"."files" ("tenant" text NOT NULL, "id" text NOT NULL, "collection" text NOT NULL, "title" text NOT NULL, "content_type" text NOT NULL, "created_by" text NOT NULL, "content" bytea NOT NULL, "version" bigint NOT NULL, "status" text NOT NULL, "error" text NULL, "updated_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("tenant", "id"));
-- create index "files_updated_idx" to table: "files"
CREATE INDEX "files_updated_idx" ON "knowledge"."files" ("tenant", "updated_at" DESC, "id");
-- create "chunks" table
CREATE TABLE "knowledge"."chunks" ("tenant" text NOT NULL, "document_id" text NOT NULL, "idx" integer NOT NULL, "text" text NOT NULL, "embedding" public.vector(1024) NOT NULL, PRIMARY KEY ("tenant", "document_id", "idx"), CONSTRAINT "chunks_tenant_document_id_fkey" FOREIGN KEY ("tenant", "document_id") REFERENCES "knowledge"."documents" ("tenant", "id") ON UPDATE NO ACTION ON DELETE CASCADE);

-- +goose Down
-- reverse: create "chunks" table
DROP TABLE "knowledge"."chunks";
-- reverse: create index "files_updated_idx" to table: "files"
DROP INDEX "knowledge"."files_updated_idx";
-- reverse: create "files" table
DROP TABLE "knowledge"."files";
-- reverse: create index "documents_collection_idx" to table: "documents"
DROP INDEX "knowledge"."documents_collection_idx";
-- reverse: create "documents" table
DROP TABLE "knowledge"."documents";
-- reverse: Add new schema named "knowledge"
DROP SCHEMA "knowledge" CASCADE;
