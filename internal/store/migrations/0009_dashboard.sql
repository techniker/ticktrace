-- +goose Up
-- Admin-defined dashboard content: links and Markdown text blocks,
-- shown in position order. Every statement is idempotent.
CREATE TABLE IF NOT EXISTS dashboard_link (
  id bigserial PRIMARY KEY,
  position int NOT NULL,
  title text NOT NULL CHECK (title <> ''),
  url text NOT NULL CHECK (url ~ '^https?://'));
CREATE TABLE IF NOT EXISTS dashboard_text (
  id bigserial PRIMARY KEY,
  position int NOT NULL,
  markdown text NOT NULL);

-- +goose Down
DROP TABLE IF EXISTS dashboard_text;
DROP TABLE IF EXISTS dashboard_link;
