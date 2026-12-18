-- +goose Up
INSERT INTO knowledge.collections (tenant, id, name, created_by) SELECT DISTINCT tenant, collection, '默认知识库', '' FROM knowledge.files ON CONFLICT DO NOTHING;

-- +goose Down
