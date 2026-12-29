ALTER TABLE jobs ADD COLUMN relocation_support boolean;
ALTER TABLE candidate_profiles ADD COLUMN accepted_seniority_levels text COLLATE "C";
ALTER TABLE candidate_profiles ADD COLUMN skill_aliases text COLLATE "C";
ALTER TABLE user_preferences ADD COLUMN excluded_company_ids text COLLATE "C";
ALTER TABLE user_preferences ADD COLUMN excluded_title_keywords text COLLATE "C";
ALTER TABLE user_preferences ADD COLUMN accepts_relocation boolean NOT NULL DEFAULT false;
