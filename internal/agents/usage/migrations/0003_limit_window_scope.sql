-- A window that covers part of a subscription rather than all of it
-- (Anthropic's weekly limit on one model, such as Fable's share of the week):
-- the provider's name for the kind of limit, the provider's id for the model
-- it covers when it sends one, and the model's name as the provider shows it.
-- NULL for a window that covers the whole subscription.
ALTER TABLE limit_snapshots ADD COLUMN scope_kind text;
ALTER TABLE limit_snapshots ADD COLUMN scope_model_id text;
ALTER TABLE limit_snapshots ADD COLUMN scope_model_label text;
