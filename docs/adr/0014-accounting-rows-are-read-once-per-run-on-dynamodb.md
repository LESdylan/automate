# 0014 Accounting rows are read once per run on DynamoDB

## Status

Accepted

## Context

Every governor operation reads its state row, the quota rows for the day and the month, and the ledger rows for the last two days, and reads the state row again to confirm that nothing changed in between. One run performs about eleven such operations: four mode checks, two reservations, two starts, two commits and the control step's usage report.

Measured on 2027-01-01:

| Fact | Evidence |
|---|---|
| An idle production run made 133 `GetItem`, 11 `Query` and 10 `TransactWriteItems` calls, 144 read units | CloudWatch `SuccessfulRequestLatency` sample count by operation and `ConsumedReadCapacityUnits`, table `jobradar`, one-minute periods |
| In a traced idle run on DynamoDB Local the governor state row was read 45 times, the ledger rows 23 times and each quota row 15 times, 98 of 123 reads | A temporary trace in `Store.get`, removed after the measurement |
| The run that synchronised a board of 9 postings made 225 `GetItem` calls within about one second, and its last one-unit read was refused three times | CloudWatch, and the function log at 16:48:19 UTC: `ProvisionedThroughputExceeded` after three attempts |
| The table granted 554 read units in one burst at 16:53:40 UTC and refused the third page of the same query at 16:52:22 and 16:53:22 UTC | Three consistent count queries over one partition, no retries |

DynamoDB keeps up to 300 seconds of unused capacity for bursts, may use it for its own maintenance without notice, and says the details may change ([DynamoDB burst and adaptive capacity](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/burst-adaptive-capacity.html)). The table has 10 read units a second. A run that depends on a burst of 144 units to do nothing leaves little room for real work.

## Decision

The DynamoDB store keeps the governor's accounting rows (the state row, the quota rows and the ledger rows) in memory for the length of one run.

| Rule | Detail |
|---|---|
| Scope | The cache lives in the run's context, created by `Runtime.RunMeasured`. A call made outside a run has no cache and reads the table every time |
| Rows | Only `SYS/GOVERNOR`, `QUOTA/*` and `LEDGER#*/*`. The kill switch row, the lease, reservations and all domain rows are always read from the table |
| Writes | Every write stays conditional on the row version. A successful write replaces the cached row with the row just written |
| Failure | Any failed write empties the cache, so the retry that follows reads the table |
| Operator commands | Pause and resume empty the cache before they read, because both return without writing when the state they read already matches the request |

## Consequences

| Effect | Detail |
|---|---|
| Positive | An idle run on DynamoDB Local reads 30 units instead of 112 and writes the same 16. `TestDynamoDBSteadyRunReadsAccountingRowsOnce` fails above 40 |
| Positive | A reservation can still never be admitted from a stale view: the write is refused, the cache is emptied and the retry sees the pause. `TestReadCacheCannotAdmitWorkAfterAnotherProcessPauses` |
| Positive | The governor's storage contract passes with one cache held for a whole test. `TestGovernorContractHoldsInsideOneRun` |
| Positive | Usage committed by another process between a run's start and its commit is kept: the commit is refused once, the cache is emptied and the retry adds to the stored amount. `TestReadCacheKeepsUsageRecordedByAnotherProcess` |
| Positive | A pause or resume given inside a run acts on the stored state, not on the run's view. `TestDynamoDBOperatorCommandsActOnStoredStateInsideARun` |
| Negative | A pause that another process records only in the governor row (a reservation overrun, a clock reset) is seen at the run's next governor write, which for an ordinary run is the final commit, or by the next run. Before, it was seen at the next step. A pause given through the bot, the command line or the HTTP API also sets the kill switch row, which is never cached, so it is still seen at the next step |
| Negative | A usage report read inside a run does not include usage another process committed after the run first read the rows, until the run's next write |
| Negative | If an accounting row is deleted or the clock record is reset behind a run's back, that run's next reservation is refused as a conflict, so the run ends as `skipped_duplicate` without an error, and the following run reports unreliable accounting and pauses. Before, the same run reported it. `TestReadCacheRefusesWorkWhenAccountingRowsVanish` |
| Unchanged | SQLite, PostgreSQL and the in-memory store ignore the cache |

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| Raise the table to 25 read units | Uses the whole always-free allowance of the account for one table and keeps the waste |
| Read the rows in one `TransactGetItems` call | Fewer round trips, but a transactional read costs twice the units of a consistent read, so the capacity used does not fall |
| Pass the loaded state down through the `Store` interface so each operation reads once | Changes four stores and the contract suite for a third of the saving; the repeated operations across one run would remain |
| Retry refused reads for longer | Hides the symptom and spends the run's time budget waiting |
