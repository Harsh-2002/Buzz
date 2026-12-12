CREATE TABLE playout_checkpoint (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  slot_id TEXT NOT NULL REFERENCES slots(id) ON DELETE CASCADE,
  sample INTEGER NOT NULL CHECK (sample >= 0)
) STRICT;
