## Mermaid system diagrams

### System context diagram

JobRadar42 is one bounded tick that polls Telegram, fetches allowlisted job boards and stores deltas, while n8n and the operator stay optional external actors.

```mermaid
flowchart TB
    CAND["The candidate"]
    TGAPI["Telegram Bot API"]
    GH["Greenhouse job board API"]
    LV["Lever postings API"]
    AB["Ashby posting API"]
    RSS["Optional RSS and Atom feeds"]
    N8N["Optional n8n instance"]
    OPER["Operator admin CLI"]
    HOST["AWS account or local container host"]
    subgraph SYS["JobRadar42"]
        TICK["Tick use case"]
        GOV["Resource governor"]
        STORE["Single table store"]
    end
    CAND -->|"commands and button taps"| TGAPI
    TGAPI -->|"getUpdates polled inside the tick"| TICK
    TICK -->|"notifications drained from the outbox"| TGAPI
    TICK -->|"https GET with a host allowlist"| GH
    TICK -->|"https GET paginated with skip and limit"| LV
    TICK -->|"https GET one request per board"| AB
    TICK -->|"https GET configured feeds"| RSS
    TICK --> GOV
    TICK --> STORE
    GOV --> STORE
    N8N -->|"pull events and send authenticated commands"| TICK
    OPER -->|"pause resume and source administration"| TICK
    SYS -->|"deployed into"| HOST
    GOV -->|"account usage from GetFreeTierUsage"| HOST
```

### Core component architecture

Two binaries call the same Tick use case, which depends on ports declared in the application layer and on rules in the domain layer, while infrastructure adapters implement those ports.

```mermaid
flowchart TB
    subgraph BIN["Two binaries"]
        JR["cmd/jobradar with serve tick admin mock"]
        LM["cmd/lambda"]
    end
    subgraph APP["internal/application"]
        TICK["Tick use case bounded by timeout minus 3 s"]
        PORTS["Provider SourceStore JobStore MatchStore ApplicationStore"]
        PORTS2["OutboxStore EventStore StateStore Notifier Clock UsageProvider"]
    end
    subgraph DOM["internal/domain"]
        RULES["Canonical job dedup matching and scoring rules"]
    end
    subgraph PKG["pkg"]
        GOV["resourcegovernor with its Store port"]
    end
    subgraph INFRA["internal/infrastructure"]
        FETCH["Fetch engine with Greenhouse Lever Ashby and RSS adapters"]
        DDB["DynamoDB single table adapter"]
        SQL["SQLite adapter mirroring the same table"]
        PG["PostgreSQL adapter"]
        TG["Telegram polling and webhook adapter"]
        API["Private HTTP API for events and commands"]
        FT["AWS free tier usage adapter"]
    end
    JR --> TICK
    LM --> TICK
    API --> TICK
    TICK --> RULES
    TICK --> GOV
    TICK --> PORTS
    TICK --> PORTS2
    FETCH -.->|"implements"| PORTS
    DDB -.->|"implements"| PORTS
    SQL -.->|"implements"| PORTS
    PG -.->|"implements"| PORTS
    TG -.->|"implements"| PORTS2
    FT -.->|"implements"| PORTS2
    DDB -.->|"implements"| GOV
    SQL -.->|"implements"| GOV
    PG -.->|"implements"| GOV
```

### AWS deployment architecture

On AWS the schedule is the only trigger, the worker holds the lease, and every managed resource stays inside the always-free allowances.

```mermaid
flowchart TB
    GHA["GitHub Actions assuming the deployment role over OIDC"]
    TF["Terraform plan with jq policy checks and human approval"]
    OPER["Operator mailbox"]
    TGAPI["Telegram Bot API"]
    ATS["Greenhouse Lever and Ashby hosts"]
    subgraph ACCT["One AWS account and one region"]
        SCHED["EventBridge Scheduler rate 1 minute, retries 0, event age 60 s"]
        FN["Lambda arm64 provided.al2023 256 MB 15 s zip artifact"]
        CONC["Reserved concurrency 1 when the account quota allows"]
        LEASE["Database lease fallback when reserved concurrency is refused"]
        TABLE["DynamoDB jobradar provisioned 10 RCU and 15 WCU"]
        SSM["SSM Parameter Store SecureString created outside Terraform"]
        LOGS["CloudWatch log group retention 7 days one summary line per tick"]
        FT["Free tier usage API"]
        BUD["Cost budget at USD 1 and one usage budget without actions"]
        ADMIN["Admin Lambda invoked by n8n with IAM credentials"]
    end
    GHA --> TF
    TF -->|"apply only after approval"| ACCT
    SCHED -->|"one invocation per minute"| FN
    FN --> CONC
    FN --> LEASE
    FN -->|"lease reservations and deltas"| TABLE
    FN -->|"read secrets at start"| SSM
    FN --> LOGS
    FN -->|"GetFreeTierUsage"| FT
    FN -->|"getUpdates and sendMessage"| TGAPI
    FN -->|"https GET"| ATS
    FN -->|"hard stop disables its own schedule"| SCHED
    ADMIN -->|"admin writes through the same lease"| TABLE
    BUD -->|"email alert"| OPER
```

### Docker Compose architecture

Compose starts only the selected profiles, binds published ports to the loopback interface and needs neither an AWS account nor a cluster.

```mermaid
flowchart TB
    HOST["Host loopback 127.0.0.1"]
    subgraph CORE["Profile core"]
        APP["jobradar serve with SQLite"]
    end
    subgraph DEV["Profile development"]
        APPDEV["jobradar-dev"]
        MOCK["mock"]
    end
    subgraph EMU["Profile aws-emulation"]
        APPAWS["jobradar-aws"]
        DDB["dynamodb-local in memory"]
        MOCKAWS["mock-aws"]
    end
    subgraph AUTO["Profile automation"]
        APPAUTO["jobradar-automation"]
        N8N["n8n"]
        MOCKAUTO["mock-automation"]
    end
    subgraph AI["Profile ai"]
        APPAI["jobradar-ai"]
        OLL["ollama, no published port"]
    end
    subgraph AIT["Profile ai-test"]
        APPAIT["jobradar-ai-test"]
        MOCKAI["mock-ai"]
    end
    subgraph EXT["Profile extended"]
        APPEXT["jobradar-extended"]
        PG["postgres, no published port"]
        MOCKEXT["mock-extended"]
    end
    HOST -->|"published ports"| APP
    HOST --> APPDEV
    HOST --> APPAWS
    HOST --> N8N
    HOST --> APPAI
    HOST --> APPAIT
    HOST --> APPEXT
    APPDEV --> MOCK
    APPAWS --> DDB
    APPAWS --> MOCKAWS
    N8N -->|"pull events and authenticated commands"| APPAUTO
    APPAI --> OLL
    APPAIT --> MOCKAI
    APPEXT --> PG
    APPEXT --> MOCKEXT
```

### Kubernetes deployment architecture

The Helm chart installs either a CronJob or a single replica Deployment according to the mode value, and access stays local through port-forward.

```mermaid
flowchart TB
    OP["Operator workstation"]
    KIND["kind cluster used for integration tests"]
    MODE["Helm value mode selects cronjob or server"]
    subgraph NS["Namespace jobradar"]
        SA["ServiceAccount with minimal RBAC"]
        CM["ConfigMap holding the JSON config"]
        SEC["Secret references for the bot token and the n8n key"]
        CJ["CronJob tick with concurrencyPolicy Forbid"]
        DEP["Deployment serve one replica with strategy Recreate"]
        PVC["PersistentVolumeClaim for the SQLite file"]
        NP["NetworkPolicy allowing egress to DNS, TCP 443 and the mock"]
        RQ["ResourceQuota capping namespace totals"]
        LR["LimitRange supplying default requests and limits"]
        N8N["Optional n8n component disabled by default"]
    end
    OP -->|"helm install and helm uninstall"| NS
    OP -->|"kubectl port-forward"| DEP
    KIND -->|"hosts the test release"| NS
    MODE --> CJ
    MODE --> DEP
    CJ -->|"runs cmd/jobradar tick"| SA
    DEP -->|"runs cmd/jobradar serve"| SA
    CJ --> CM
    DEP --> CM
    CJ --> SEC
    DEP --> SEC
    CJ --> PVC
    DEP --> PVC
    NP --> CJ
    NP --> DEP
    LR --> CJ
    LR --> DEP
    N8N -->|"requests a run through the private API"| DEP
```

### n8n integration architecture

n8n is a client and never a second scheduler, because it pulls bounded events and its commands enter through the same lease and governor.

```mermaid
flowchart TB
    subgraph N8NSIDE["Optional n8n on a private network"]
        PULL["Workflow pulling events on a schedule"]
        PUSH["Workflow sending authenticated commands"]
        CURSOR["Stored consumer cursor"]
    end
    subgraph CORE["JobRadar42"]
        API["Private API authenticated by bearer token"]
        EVT["Integration events TTL 7 days cap 10000"]
        LEASE["Scheduler lease in the SYS partition"]
        GOV["Resource governor"]
        TICK["Tick use case"]
    end
    ADMIN["Admin Lambda reached with IAM credentials in AWS mode"]
    PULL -->|"GET /v1/events with the after cursor"| API
    API --> EVT
    API -->|"acknowledge advances the cursor"| CURSOR
    CURSOR --> PULL
    PUSH -->|"ingest source candidates application status run"| API
    PUSH -->|"AWS mode without a public URL"| ADMIN
    API --> LEASE
    API --> GOV
    API -->|"a run request only queues work"| TICK
    ADMIN -->|"same lease and governor"| LEASE
    TICK --> EVT
    GOV -->|"refuses work above the cutoff"| API
```

### Job discovery sequence

One tick handles control and Telegram under an emergency reservation, then takes the lease, reserves and runs the ordinary steps inside its deadline.

```mermaid
sequenceDiagram
    participant Scheduler
    participant Tick
    participant State
    participant Governor
    participant Store
    participant Provider
    participant Telegram
    participant Outbox
    Scheduler->>Tick: invoke with a deadline of timeout minus 3 s
    Tick->>Governor: reserve control capacity from the emergency pool
    Tick->>State: control step
    Note over Tick,Governor: the usage step runs here when an AWS usage provider is configured
    Tick->>Telegram: telegram step, getUpdates or queued webhook updates
    Tick->>State: take the scheduler lease by conditional write
    Tick->>Governor: settle expired reservations as fully used
    Tick->>State: stop if paused
    Tick->>Governor: reserve the worst case tick cost
    Governor-->>Tick: reservation granted or refused
    Tick->>Store: discovery step, load sources and keep due ones
    Tick->>Provider: fetch while tokens budget and deadline allow
    Provider-->>Tick: postings new cache state notModified and stats
    Tick->>Store: normalize dedup persist and match
    Tick->>Outbox: queue matches and append integration events
    Note over Tick,Store: optional AI step then optional source discovery step
    Tick->>Outbox: notify step drains the outbox
    Tick->>Telegram: sendMessage
    Tick->>Store: heartbeat step
    Tick->>Governor: commit actual usage
    Tick->>State: release the lease
```

### Job matching sequence

Matching scores only new or changed jobs, reports unknown dimensions and rejects a job only on a confirmed incompatibility in a dimension configured as hard.

```mermaid
sequenceDiagram
    participant Tick
    participant JobStore
    participant Matcher
    participant Profile
    participant MatchStore
    participant Outbox
    Tick->>JobStore: read jobs created or changed during discovery
    JobStore-->>Tick: canonical job with a 1 KB excerpt and extracted fields
    Tick->>Profile: load profile preferences and hard dimension settings
    Profile-->>Tick: weights skills 30 seniority 25 geography 20 experience 15 languages 10
    Tick->>Matcher: score the job against the candidate
    Matcher->>Matcher: category and title verdict
    Matcher->>Matcher: seniority and employment type verdicts
    Matcher->>Matcher: geography and remote eligibility verdict
    Matcher->>Matcher: skills experience and languages verdicts
    Matcher-->>Tick: verdicts compatible incompatible or unknown with a score from 0 to 1
    Note over Matcher: unknown scores 0.5 and is reported, experience up to 2 years above is soft
    Matcher->>Matcher: reject only on a confirmed incompatibility in a hard dimension
    Matcher->>Matcher: weighted sum times 100 gives the final score
    Matcher-->>Tick: score and explanation with matched and missing skills
    Tick->>MatchStore: write MATCH under USER with an inverted time sort key
    Tick->>Outbox: queue a notification when the score is 60 or more
    Note over Tick,Outbox: job text is untrusted data and is never interpreted as instructions
```

### Notification sequence

Notifications leave through the outbox at a bounded rate, the first sync of a source stays silent, and a paused tick still polls so that resume works.

```mermaid
sequenceDiagram
    participant Tick
    participant Outbox
    participant State
    participant Telegram
    participant Candidate
    Tick->>Outbox: notify step reads entries ordered by time
    Outbox-->>Tick: pending notifications for the allowlisted chat
    Note over Tick,Outbox: the first sync of a source is a silent baseline
    loop at most 1 message per second per chat and capped per tick
        Tick->>Telegram: sendMessage with the score explanation
        Telegram-->>Candidate: message with Apply Save Ignore Applied and feedback buttons
        Telegram-->>Tick: delivery result
        Tick->>Outbox: delete the entry on delivery
    end
    Tick->>State: keep the remaining entries for the next tick
    Candidate->>Telegram: tap a button or send a command
    Tick->>Telegram: telegram step of the next tick reads updates
    Telegram-->>Tick: callback queries and commands from allowlisted user ids only
    Tick->>State: persist the new offset and the application state change
    Note over Tick,Telegram: a paused tick still polls Telegram so resume works
```

### Resource reservation sequence

Capacity is reserved before work and committed after it, so a crash never returns capacity to the pool.

```mermaid
sequenceDiagram
    participant Tick
    participant Governor
    participant Period
    participant Usage
    Tick->>Governor: settle expired open reservations
    Governor->>Period: mark them fully used and keep claimed unchanged
    Tick->>Usage: read account wide usage
    Usage-->>Governor: provider actual and local used in the last 24 h
    Governor->>Governor: effective equals max of local used and provider actual plus the last 24 h
    Tick->>Governor: Reserve with the tick id and the worst case cost
    Governor->>Period: one transaction creating the reservation and adding cost to claimed
    Period-->>Governor: condition claimed less than or equal to cutoff minus cost holds
    Governor-->>Tick: reservation granted
    Note over Governor,Period: the same id returns the existing reservation, so retries are idempotent
    Tick->>Tick: run the fetch match and notify work
    Tick->>Governor: Commit with the actual cost
    Governor->>Period: claimed plus actual minus reserved and used plus actual
    Governor-->>Tick: mode recomputed from utilization and forecast
    Tick->>Governor: Release only when the work provably never started
    Note over Tick,Period: a refused reservation degrades the mode and the tick does less work
```

### Emergency shutdown sequence

A pause is a state flag checked before any work, and the hard stop also disables the schedule so that recovery is manual.

```mermaid
sequenceDiagram
    participant Operator
    participant Telegram
    participant Tick
    participant State
    participant Governor
    participant Scheduler
    Operator->>Telegram: send the pause command
    Tick->>Telegram: getUpdates inside the current tick
    Telegram-->>Tick: pause from an allowlisted user id
    Tick->>State: write paused reason actor and time in SYS/STATE
    Tick->>Governor: take capacity from the emergency pool up to 95 percent
    Governor-->>Tick: emergency notice granted once per state change
    Tick->>Telegram: send the emergency notice
    Note over Tick,State: every later tick reads the state first and stops before reserving
    Tick->>Telegram: a paused tick still polls so resume works
    Operator->>Tick: hard stop through the admin CLI
    Tick->>Scheduler: disable its own schedule with the emergency control permission
    Scheduler-->>Tick: schedule disabled and no further invocations
    Note over Operator,Scheduler: recovery is manual through the CLI or the console
    Operator->>Telegram: send the resume command
    Tick->>State: clear paused only after an explicit resume
```

### Adaptive scheduler state machine

Each source moves between the five states, and its interval is the base tier interval times the failure backoff times the mode factor with jitter.

```mermaid
stateDiagram-v2
    state "active" as S1
    state "backoff" as S2
    state "open" as S3
    state "half_open" as S4
    state "disabled" as S5
    [*] --> S1
    S1 --> S2 : a fetch fails and the failure count increases
    S2 --> S1 : a fetch succeeds and the failure count resets
    S1 --> S3 : 5 consecutive failures open the breaker
    S2 --> S3 : 5 consecutive failures open the breaker
    S3 --> S4 : the host cooldown elapses
    S4 --> S1 : the probe succeeds
    S4 --> S3 : the probe fails
    S1 --> S5 : the operator disables the source
    S2 --> S5 : the operator disables the source
    S3 --> S5 : the operator disables the source
    S5 --> S1 : the operator enables the source
    note right of S1
        interval equals base x failure backoff x mode factor plus or minus 10 percent jitter
        failure backoff is 2 raised to the failure count capped at 24 h
        base intervals are high 5 min medium 20 min normal 60 min low 4 h
        tier is recomputed daily from company list relevant job rate frequency and reliability
    end note
```

### Resource governor state machine

The governor degrades immediately on utilization or forecast, recovers one level at a time after 30 minutes of margin and fails closed when its ledger cannot be read.

```mermaid
stateDiagram-v2
    state "NORMAL under 50 percent" as M1
    state "OPTIMIZED 50 to 70 percent" as M2
    state "RESTRICTED 70 to 80 percent" as M3
    state "CRITICAL 80 to 90 percent" as M4
    state "PAUSED 90 percent or more" as M5
    [*] --> M1
    M1 --> M2 : utilization or forecast reaches 50 percent
    M2 --> M3 : utilization or forecast reaches 70 percent
    M3 --> M4 : utilization or forecast reaches 80 percent
    M4 --> M5 : utilization or forecast reaches 90 percent
    M5 --> M4 : recovery after 30 minutes of margin
    M4 --> M3 : recovery after 30 minutes of margin
    M3 --> M2 : recovery after 30 minutes of margin
    M2 --> M1 : recovery after 30 minutes of margin
    M1 --> M3 : provider usage older than 36 h caps the mode
    M2 --> M3 : provider usage older than 36 h caps the mode
    M3 --> M5 : provider usage older than 72 h
    M4 --> M5 : provider usage older than 72 h
    M1 --> M5 : manual pause or an unreadable ledger
    M2 --> M5 : manual pause or an unreadable ledger
    M3 --> M5 : manual pause or an unreadable ledger
    M4 --> M5 : manual pause or an unreadable ledger
    note right of M5
        forecast equals used plus recent velocity times the time left in the period
        the mode is the worst of utilization and forecast
        OPTIMIZED doubles normal and low intervals
        RESTRICTED skips low tier discovery AI and non essential events
        CRITICAL fetches the high tier only and PAUSED fetches nothing
        a manual pause stays until an explicit resume
    end note
```

### Entity relationship diagram

All entities live in the single table jobradar, mirrored by SQLite, and the relationships below are key prefixes rather than foreign keys.

```mermaid
erDiagram
    SOURCE {
        string partitionKey PK "SRC"
        string sortKey "sourceID"
    }
    MEMBERSHIP {
        string partitionKey PK "SRC#sourceID"
        string sortKey "J#externalID"
    }
    JOB {
        string partitionKey PK "JOB#jobID"
        string sortKey "META"
    }
    USER {
        string partitionKey PK "USER#userID"
        string sortKey "META PROFILE PREFS"
    }
    MATCH {
        string partitionKey PK "USER#userID"
        string sortKey "MATCH#invertedTime#jobID"
    }
    QUOTA {
        string partitionKey PK "QUOTA"
        string sortKey "M#yyyy-mm and D#yyyy-mm-dd"
    }
    SOURCE ||--o{ MEMBERSHIP : "one query per changed sync"
    MEMBERSHIP }o--|| JOB : "resolves to"
    JOB ||--o{ DEDUPKEY : "pk DEDUP kind hash, kinds U and K"
    COMPANY ||--o{ JOB : "pk CO companyID"
    USER ||--o{ MATCH : "newest first"
    JOB ||--o{ MATCH : "scored in"
    USER ||--o{ APPLICATION : "APP and FB items in the user partition"
    MATCH ||--o{ OUTBOX : "pk OUTBOX sk time id"
    SYSSTATE ||--o{ EVENT : "pk SYS cursors and pk EVT sortable id"
    QUOTA ||--o{ RESERVATION : "pk RSV claims capacity"
    QUOTA ||--o{ LEDGER : "pk LEDGER month sk day"
```

### CI/CD pipeline

This is the design. The current workflow has no plan, deployment or apply job; [engineering](engineering.md#cicd-pipeline) lists the jobs that exist.

Pull requests run the repository gate and the validation stages that extend it without touching a cloud account, while packaging and deployment planning lead to an apply that only a human can approve.

```mermaid
flowchart TB
    EV["Pull request or push to main or develop"]
    CACHE["Cached tools keyed on the bootstrap script and go.sum"]
    INIT["make init pins the toolchain"]
    GATE["make gate"]
    STATIC["gofmt go vet golangci-lint and the comment policy check"]
    UNIT["go test with the race detector"]
    TRAIL["Commit trailer check on pull requests"]
    CONTRACT["Adapter contract tests"]
    AUDIT["Dependency audit"]
    INTEG["Integration tests against mocks"]
    BUILD["Docker build for arm64 and amd64 by cross compilation"]
    SCAN["Container image scan"]
    TFV["terraform fmt and validate"]
    PLAN["terraform plan saved as JSON"]
    JQ["jq policy checks rejecting prohibited resources"]
    HELM["helm lint"]
    SMOKE["kind smoke test"]
    PKG["Package the Lambda zip with the bootstrap binary"]
    APPROVE["Human approval in a protected environment"]
    APPLY["terraform apply with the OIDC deployment role"]
    EV --> CACHE --> INIT --> GATE
    GATE --> STATIC
    GATE --> UNIT
    GATE --> TRAIL
    GATE --> CONTRACT
    GATE --> AUDIT
    AUDIT --> INTEG
    INTEG --> BUILD --> SCAN
    INTEG --> TFV -->|"no cloud account on pull requests"| PLAN --> JQ
    INTEG --> HELM --> SMOKE
    SCAN --> PKG
    JQ --> PKG
    SMOKE --> PKG
    PKG --> APPROVE --> APPLY
```

### Infrastructure provisioning workflow

Terraform provisions only the approved resources, secrets are created outside it, and apply or destroy always needs a separate human approval.

```mermaid
flowchart TB
    START["Operator selects the environment configuration"]
    SECRETS["Create SSM SecureString parameters outside Terraform"]
    INIT["terraform init with pinned providers and a committed lock file"]
    STATE["Local state by default, S3 or HCP Terraform covered by an ADR"]
    PLAN["terraform plan written to a file and exported as JSON"]
    REVIEW["Human review of the plan"]
    POLICY["jq policy checks over the plan JSON"]
    REJECT["Reject EKS NAT gateways Elastic IPs RDS load balancers provisioned concurrency autoscaling and on demand billing"]
    MODULES["Modules lambda scheduler dynamodb iam observability budgets and OIDC"]
    APPROVE["Explicit human approval"]
    APPLY["terraform apply with the deployment role assumed over OIDC"]
    OUTPUTS["Outputs for non sensitive integration configuration"]
    VERIFY["Smoke tick and governor check against the created table"]
    DESTROY["terraform destroy only after a separate approval"]
    START --> SECRETS --> INIT --> PLAN
    INIT --> STATE
    PLAN --> MODULES
    PLAN --> REVIEW
    PLAN --> POLICY
    POLICY -->|"prohibited resource found"| REJECT
    REJECT -->|"fix the configuration"| START
    POLICY -->|"approved list only"| APPROVE
    REVIEW --> APPROVE
    APPROVE --> APPLY
    APPLY --> OUTPUTS --> VERIFY
    VERIFY -->|"capacity or policy drift"| DESTROY
```
