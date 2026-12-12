-- Optional member display-name hint carried from the operator CLI to the
-- first redemption. Device invites leave it null.
ALTER TABLE invites ADD COLUMN display_name TEXT;
