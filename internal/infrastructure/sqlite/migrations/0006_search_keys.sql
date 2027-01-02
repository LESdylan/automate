ALTER TABLE candidate_profiles ADD COLUMN chat_keys TEXT;
ALTER TABLE user_preferences ADD COLUMN chat_keys TEXT;
ALTER TABLE sources ADD COLUMN rematch_after TEXT;
