-- +goose Up
CREATE EXTENSION IF NOT EXISTS vector SCHEMA public;

-- +goose Down
DROP EXTENSION IF EXISTS vector;
