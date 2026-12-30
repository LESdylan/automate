# Agent harness

Several AI tools change this repository: Claude Code, Codex, Antigravity, Gemini CLI, Qwen Code and
opencode. The harness is the small set of files that gives all of them the same rules and the same
methods, so the result does not depend on which tool did the work.

## Files

| File | Purpose | Read by |
|---|---|---|
| `AGENTS.md` | The rules. It wins over any skill | Every tool below |
| `CLAUDE.md` | One line that imports `AGENTS.md` | Claude Code, which otherwise skips `AGENTS.md` when a `CLAUDE.md` exists |
| `.agents/skills/` | Skills, one folder each, in the Agent Skills `SKILL.md` format | Codex, Antigravity, Gemini CLI, Qwen Code, opencode |
| `.claude/skills` | A link to `.agents/skills/` | Claude Code |
| `CLAUDE.local.md` | A person's private notes; ignored by git | Claude Code on that computer only |

| Tool | Rules file | Skills folder | Source |
|---|---|---|---|
| Claude Code | `CLAUDE.md`, which imports `AGENTS.md` | `.claude/skills` | [memory](https://code.claude.com/docs/en/memory), [skills](https://code.claude.com/docs/en/skills) |
| Codex CLI | `AGENTS.md`, 32 KiB combined limit | `.agents/skills` | [AGENTS.md](https://learn.chatgpt.com/docs/agent-configuration/agents-md), [skills](https://learn.chatgpt.com/docs/build-skills) |
| Antigravity | `AGENTS.md` | `.agents/skills` | [rules](https://antigravity.google/docs/rules/), [skills](https://antigravity.google/docs/skills) |
| Gemini CLI | `AGENTS.md` only when added to `context.fileName` | `.agents/skills` | [context](https://geminicli.com/docs/cli/gemini-md/), [skills](https://geminicli.com/docs/cli/skills/) |
| Qwen Code | `AGENTS.md` | `.agents/skills` | [memory](https://qwenlm.github.io/qwen-code-docs/en/users/features/memory/), [skills](https://qwenlm.github.io/qwen-code-docs/en/users/features/skills/) |
| opencode | `AGENTS.md` | `.agents/skills` or `.claude/skills` | [rules](https://opencode.ai/docs/rules/), [skills](https://opencode.ai/docs/skills/) |

The table records what each tool's documentation says. [Tested here](#what-was-tested) lists what
was actually run.

## Skills in the repository

Each folder is a byte-for-byte copy of the source at the commit shown, plus the source's licence as
`LICENSE.upstream`. Nothing inside a skill folder is edited; where a skill disagrees with this
project, the override is written in `AGENTS.md`.

| Skill | Use | Source | Commit | Licence |
|---|---|---|---|---|
| `ponytail` | Keep a change as small as the task allows | [DietrichGebert/ponytail](https://github.com/DietrichGebert/ponytail) `skills/ponytail` | `c01848810e99` | MIT |
| `ponytail-review` | Review a change for needless complexity | same, `skills/ponytail-review` | `c01848810e99` | MIT |
| `tdd` | Test first | [mattpocock/skills](https://github.com/mattpocock/skills) `skills/engineering/tdd` | `558baad362af` | MIT |
| `diagnosing-bugs` | Find the cause before fixing | same, `skills/engineering/diagnosing-bugs` | `558baad362af` | MIT |
| `grill-me`, `grilling` | Question an unclear request until it is decided | same, `skills/productivity/` | `558baad362af` | MIT |
| `verification-before-completion` | Evidence before any claim of done | [obra/superpowers](https://github.com/obra/superpowers) `skills/verification-before-completion` | `522986dabe61` | MIT |
| `terraform-skill` | Terraform state, modules, testing and security | [antonbabenko/terraform-skill](https://github.com/antonbabenko/terraform-skill) `skills/terraform-skill` | `f5a195992d84` | Apache-2.0 |
| `terraform-style-guide` | HashiCorp's HCL style | [hashicorp/agent-skills](https://github.com/hashicorp/agent-skills) `plugins/terraform/skills/terraform-style-guide` | `5e30fa5c867b` | MPL-2.0 |
| `github-actions-hardening` | Threat-model a workflow | [github/awesome-copilot](https://github.com/github/awesome-copilot) `skills/github-actions-hardening` | `ea868734db30` | MIT |
| `documentation-and-adrs` | Decision records and documents that follow the code | [addyosmani/agent-skills](https://github.com/addyosmani/agent-skills) `skills/documentation-and-adrs` | `abeb209c43eb` | MIT |

## Reviewed and not taken

| Skill | Source | Reason |
|---|---|---|
| `golang-security` | samber/cc-skills-golang | Its header pre-approves every `git` and `go` command, so a push would need no confirmation. It also names `text/template` as escaping output, which it does not |
| `differential-review` | trailofbits/skills | Its header pre-approves any shell command while it reads untrusted pull-request text. It depends on other parts of its plugin, and its licence is share-alike |
| `improve-codebase-architecture` | mattpocock/skills | Needs three other skills and builds a report page that loads scripts from a public CDN |
| `systematic-debugging` | obra/superpowers | Covers the same ground as `diagnosing-bugs`, and its helper script is for Node |
| `k8s-security-policies` | wshobson/agents | Examples include cluster-wide secret readers and wildcard roles, and it brings in Gatekeeper and Istio, which this project does not use |

## How a skill is added or updated

| Step | Check |
|---|---|
| 1. Clone the source at a named commit into an empty folder outside the repository | The commit hash is recorded |
| 2. Read every file of the skill | No instruction to ignore other rules, send data anywhere, hide an action or add attribution |
| 3. Read the header of `SKILL.md` | No `allowed-tools`, `hooks` or `model` key. A key that pre-approves tools is a reason to refuse the skill |
| 4. List what it tells an agent to run | Nothing that installs, pushes, applies or downloads and executes |
| 5. Copy the folder unchanged and add the source's licence as `LICENSE.upstream` | `diff -r` against the clone shows only the licence file |
| 6. Add a row to the table above, and an override in `AGENTS.md` for each conflict with the rules | The pull request is reviewed by the owner |

Scripts inside a skill are never run during this review.

## Audits the repository already runs

A skill advises; these commands decide.

| Command | Checks |
|---|---|
| `make gate` | Formatting, `go vet`, `golangci-lint`, the comment rule, tests with the race detector |
| `make audit` | Known vulnerabilities in dependencies |
| `make infra-validate` | Terraform formatting and validation |
| `make infra-policy` | The [policy check](../adr/0012-infrastructure-policy-checks-with-jq-over-the-plan-json.md) on the plan, including each forbidden resource |
| `scripts/check-api.sh` | The OpenAPI file and the event schemas |
| `make k8s-lint` | The chart and its accepted and refused value sets |
| CI | All of the above, plus the commit trailer check |

## What was tested

| Check | Result |
|---|---|
| Every file of each skill above was read before it was copied | Done at the commits listed |
| Each copied folder is identical to its source | `diff -r` shows only `LICENSE.upstream` |
| `make gate` with the skills present | Passes |
| Claude Code, started in the repository, asked for the title of its rules file and its skills | Named this `AGENTS.md` and the skills from this folder |
| Antigravity (`agy`), same question | Same answer |

`grill-me` did not appear in either answer. Its header marks it as started by a person only, so
a tool does not offer it to the model. Codex, Gemini CLI, Qwen Code and opencode were not run
here; their rows in the first table come from their documentation.

## Limits

- A skill is text an agent may follow or ignore. Only the commands in the audit table are enforced.
- The copies do not update themselves. A skill changes only through the steps above.
- Some skills show examples in other languages or with comments in them. The overrides in
  `AGENTS.md` apply to what an agent writes, not to those examples.
