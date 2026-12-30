# 0010 No comments in source files

## Status

Accepted

## Context

Comments drift from the code they describe and are not checked by any compiler. This repository already enforces the opposite convention mechanically: `tests/policy/comments_test.go` parses every Go file with `go/parser` in comment mode and fails on any comment that is not a `//go:` directive, and `scripts/check-no-comments.sh` scans shell, YAML, HCL, TOML, Makefile, Dockerfile and ignore files for comment lines and trailing comments. Both run inside `make gate`.

## Decision

No prose comments in any source file. Only tool directives are permitted.

| Allowed | Example |
|---|---|
| Go build and embed directives | `//go:build`, `//go:embed` |
| Shebang | `#!/usr/bin/env bash` on the first line of a script |
| Docker syntax directive | `# syntax=` |

Everything else is forbidden, including `//nolint` suppressions. Explanation belongs in Markdown under `docs/`.

Two files or folders are outside the rule, each for a stated reason:

| Outside the rule | Reason |
|---|---|
| `.env.example` | It is the setup guide a person fills in; each setting says how to obtain it. The shell check never covered this file |
| `.agents/skills/` | Third-party skill files are kept exactly as published so they can be compared with their source. `scripts/check-no-comments.sh` skips this folder |

## Consequences

| Effect | Detail |
|---|---|
| Positive | Intent must be carried by names, types and structure, which the compiler and the linter do check |
| Positive | A lint finding is fixed rather than suppressed, because inline suppression is not available |
| Positive | Documentation has one home, so a reader looking for reasoning finds it in `docs/` instead of guessing which file holds it |
| Positive | The rule is enforced by a test and a script, not by review discipline |
| Negative | Non-obvious constraints must be expressed as a named constant, a named function or a document reference, which takes more effort than a comment |
| Negative | Markdown is not scanned by either check, so documentation quality is a review responsibility |
| Negative | The shell check matches any line beginning with `#` and any ` # ` sequence, so a literal `#` inside a string can be rejected and must be rewritten |

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| Ordinary explanatory comments | The convention this repository has already chosen and enforced |
| Documentation comments only, for exported identifiers | The policy test cannot distinguish intent from prose, and a partial exemption would be argued at every review |
| `//nolint` suppressions with a justification comment | Both a comment and a way to silence the checks that replace comments |
| A convention without a test | Drifts on the first deadline; the existing test makes the rule observable |
| Moving explanation into commit messages | Not reachable from the working tree, and this repository's trailer check constrains commit content |
