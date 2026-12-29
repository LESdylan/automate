# Deferred sources

## SmartRecruiters

The [SmartRecruiters Posting API](https://developers.smartrecruiters.com/docs/posting-api) documents API key or OAuth authentication. Defer the adapter until authorized credentials, access terms, request bounds and mapping fixtures are available. The MVP excludes the additional credential workflow.

## RSS and Atom

No longer deferred. See [RSS and Atom feeds](rss.md).

## Workday

No endpoint is assumed. Defer direct ingestion until an authorized feed, documented access rules and stable identity fixtures are available. Use official alert emails through optional n8n where authorized.

## Email alerts

Official alert emails through n8n are the supported route for platforms without verified open access. The [email ingestion workflow](../automation/02-email-job-ingestion.md) ships inactive; it requires authorized mailbox access. Submit normalized evidence through authenticated, governed ingestion and keep n8n storage separate.
