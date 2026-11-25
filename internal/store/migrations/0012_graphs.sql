-- +goose Up
-- Graph definitions: named, embeddable PNG graphs. server_ids cannot
-- carry a foreign key, so the store validates ids on write and a trigger drops
-- a removed server from every definition. Every statement is idempotent.
CREATE TABLE IF NOT EXISTS graph_definition (
  id bigserial PRIMARY KEY,
  slug text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9-]{1,64}$'),
  type text NOT NULL CHECK (type IN ('offset','comparison','req_rate','refclock_offset','temperature','satellites','stability')),
  server_ids bigint[] NOT NULL DEFAULT '{}',
  default_range text NOT NULL DEFAULT '24h' CHECK (default_range IN ('1h','24h','7d','30d','1y')),
  title text NOT NULL DEFAULT '' CHECK (char_length(title) <= 200),
  public bool NOT NULL DEFAULT false,
  created_ns bigint NOT NULL);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION graph_definition_drop_server() RETURNS trigger AS $$
BEGIN
  UPDATE graph_definition SET server_ids = array_remove(server_ids, OLD.id) WHERE server_ids @> ARRAY[OLD.id];
  RETURN OLD;
END
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS graph_definition_drop_server ON server;
CREATE TRIGGER graph_definition_drop_server BEFORE DELETE ON server
  FOR EACH ROW EXECUTE FUNCTION graph_definition_drop_server();

-- +goose Down
DROP TRIGGER IF EXISTS graph_definition_drop_server ON server;
DROP FUNCTION IF EXISTS graph_definition_drop_server();
DROP TABLE IF EXISTS graph_definition;
