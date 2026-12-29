DROP INDEX source_memberships_job;
CREATE INDEX source_memberships_job ON source_memberships(job_id, source_id, external_id);
