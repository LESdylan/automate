ALTER TABLE candidate_profiles ADD COLUMN chat_keys text COLLATE "C";
ALTER TABLE user_preferences ADD COLUMN chat_keys text COLLATE "C";
ALTER TABLE sources ADD COLUMN rematch_after text COLLATE "C";
