ALTER TABLE jobs ADD COLUMN relocation_support INTEGER;
ALTER TABLE candidate_profiles ADD COLUMN accepted_seniority_levels TEXT;
ALTER TABLE candidate_profiles ADD COLUMN skill_aliases TEXT;
ALTER TABLE user_preferences ADD COLUMN excluded_company_ids TEXT;
ALTER TABLE user_preferences ADD COLUMN excluded_title_keywords TEXT;
ALTER TABLE user_preferences ADD COLUMN accepts_relocation INTEGER NOT NULL DEFAULT 0;
