# Advisory review setup and operations

KUB-139 adds an advisory Ergo/Ponytail review to pull requests. It is separate
from `.github/workflows/ci.yml`; build, test, lint and the headless jobs remain
the merge gate. The reviewer reports findings and never edits code.

## Local review before a PR

KUB-140 adds `make review`, a local entry point to the same reviewer. It is for
reviewing real work before a pull request exists. It needs no GitHub
configuration and does not use GitHub OIDC, repository AWS keys, a credential
broker, a PR comment, or sudo. It prints the review to stdout and never edits
code, stages files, or posts anything.

```sh
make review                      # diff against local main
make review BASE=origin/main     # choose another base
make review BASE=HEAD~3          # any branch, tag or commit works
```

`BASE` defaults to `main`. The review diff is assembled in layers: commits
from `git merge-base BASE HEAD` to `HEAD`, then staged changes, then unstaged
working-tree changes. That keeps committed and staged work visible even if a
later working-tree edit hides it. Untracked files are excluded unless you opt in:

```sh
git add -N path/to/new-file       # intent-to-add; use `git add -N .` for all
make review
```

`make review` does not run `git add` for you. Ordinary `git add <paths>` works
too; the point is to make new files visible in `git diff`.

Prerequisites:

- Node.js >=22.19.0 and Git on `PATH`.
- A Pi runtime. The local runner uses `PI_CLI=/path/to/pi/dist/cli.js` when
  set, otherwise `.github/advisory-reviewer/node_modules` when present
  (install the pinned runtime with
  `cd .github/advisory-reviewer && npm ci --ignore-scripts`), otherwise `pi` on
  `PATH`. The pinned runtime is preferred because CI uses Pi 1.10.0.
- Existing Pi/Bedrock authentication. Sign in with `/login amazon-bedrock` in
  Pi, or provide an ambient AWS credential source (`AWS_PROFILE`,
  `AWS_REGION`, IAM keys, ECS/IRSA, or `AWS_BEARER_TOKEN_BEDROCK`). The runner
  copies `auth.json` and `models.json` from `~/.pi/agent` (or
  `PI_CODING_AGENT_DIR`) into a private temporary directory and never prints
  them. The auth copy is a regular private file in a directory separate from
  the prompt-visible diff/base directory, and known credential values from it
  are added to the output scrubber. It preserves the developer's provider
  configuration and applies the same Ergo model identity and pricing as CI.
  Local runs allow 65,536 output tokens and a 32 MiB JSON stream so large
  diffs can finish; the CI workflow keeps its 8,192-token and 8 MiB limits.

  Ergo 1.0 supports a 1,000,000-token context window. Pi's catalog lists
  1,048,576; the shared model override pins the confirmed 1,000,000 ceiling
  and preserves a smaller developer override rather than exceeding it. The
  local 65,536 value is an output-token cap, not a context-window setting.

The local runner cannot create CI's separate-UID sandbox without sudo. Pi runs
with the developer's permissions, so review only checkouts and files you trust.
The runner limits Pi to read/search tools, gives it a temporary snapshot of
tracked working-tree files instead of the live checkout, keeps relative
symlinks inside that snapshot, and rejects output that contains known
credential material. SIGINT and SIGTERM kill the reviewer and remove both
temporary directories.

The reviewer runs with the same vendored Ponytail prompt, review contract,
`us.amazon.ergo-1.0` model, thinking setting and `read,grep,find,ls` allowlist
as CI. It receives a temporary base checkout, a temporary snapshot of tracked
working-tree files, and a bounded diff; the live checkout is not the reviewer's
working directory, and untracked files are not visible to it. The runner uses
the same output parser, sanitizer and cost calculation as the PR path. It
prints diagnostics and cost to stderr, and the review itself to stdout.

Large diffs are split at file boundaries into deterministic chunks of at most
256 KiB. A file too large for one chunk is split with its header repeated on
every piece. At most four chunks (1 MiB total) are reviewed; the hard limit is
named in the review's `Not checked` line and on stderr, with the affected
files. Each chunk gets its own model call, and findings are merged by path and
line, renumbered, and capped at 12 before the single review is printed or
posted. Local timeouts apply per chunk; the CI review budget covers all chunks
together.

A successful review exits 0 whether or not it has findings: it is advisory.
Failures are classified and reported separately: timeout/deadline,
authentication/authorization (only when Pi reports auth evidence), model or
service errors, malformed output, and context/output-limit (oversized review)
failures. Non-auth failures never claim a credentials problem. Missing Node,
Git, Pi, a bad base, an empty diff and invalid reviewer output also exit
nonzero and say that no review was produced. Those messages are
setup/infrastructure failures, not code findings.

For debugging, `KEEP_REVIEW_TEMP=1 make review` keeps the temporary review
files and the separate auth copy and prints their paths. Both contain
sensitive data; delete them when done.

## What runs

`.github/workflows/advisory-review.yml` has two jobs:

1. `review` reads the PR diff and checks it out as data, then runs Pi in print
   mode with Amazon Bedrock `us.amazon.ergo-1.0`, thinking off, and only the
   `read`, `grep`, `find` and `ls` tools. It has no repository or pull-request
   write permission; its only `write` scope is `id-token: write` for OIDC.
2. `publish` downloads the bounded result and creates or updates one comment.
   It is the only job with `pull-requests: write`. It never checks out PR code.

The comment contains a hidden `kubetorio-advisory-review:v1` marker. Later
pushes update that comment; duplicate marker comments created by the workflow
are removed. Chunked reviews are aggregated into this one comment, so a large
PR does not produce a comment per chunk. Reviewer failures, timeouts,
malformed output and missing configuration produce an infrastructure notice
that explicitly says it is not a code finding. The job is `continue-on-error`;
do not add it to required status checks. Consider a blocking policy only after
measuring precision on real PRs.

The workflow uses `pull_request_target` so fork PRs cannot replace the workflow
or helper scripts. The workflow, helpers and base checkout come from the PR
base SHA. The PR head is only review input:

- `npm ci` runs in the trusted base checkout, never in the PR checkout.
- No PR title, body or branch name is interpolated into a prompt or shell
  command.
- No `make`, test suite or package script from the PR is executed.
- The model runs as an unprivileged user with read/search tools only. It cannot
  write to the workspace, and `bash`, `edit` and `write` are not enabled.
- Pi's environment is rebuilt with only the model endpoint, region and a
  loopback credential-broker URI. AWS keys, the GitHub token and the OIDC
  request token are not passed to Pi.
- Short-lived AWS credentials live in a broker process under a different UID.
  The model user cannot read the broker's environment. The runner temp
  directory is mode 0700 before Pi starts.
- Output is size-limited, parsed from Pi's JSON event stream, checked for the
  required review shape and file/line references, screened for credential
  material, and stripped of active @mentions before the publisher sees it.

Use GitHub-hosted ephemeral runners. A self-hosted runner would need an
equivalent UID, temp-directory and network sandbox before this should be
enabled.

### Pinning

| Component | Pin |
| --- | --- |
| Pi | `@earendil-works/pi-coding-agent` **1.10.0**, exact version in `package.json` and `package-lock.json` |
| Ponytail | **5.4.0**, commit `4b36f09c2754e7663f93afe1ee8b79b684e59356`; vendored `skills/ponytail-review/SKILL.md` with SHA-256 `d8cd6b9566e0c92907a6fd9a503860a4e332548f4a2c078aba63ab213d5a89da` |
| Ergo | `us.amazon.ergo-1.0` (US cross-region inference profile) |
| Actions | checkout 6.1.0 (6.0.3 is the first release that accepts a 64-character SHA-256 commit as `ref`), setup-node 4.4.0, configure-aws-credentials 4.3.1, upload-artifact 4.6.2, download-artifact 4.3.0; full commit SHAs |

`PONYTAIL-PROVENANCE.md` describes the prompt update procedure. The vendored
prompt is MIT licensed; its license is in `ponytail-LICENSE.txt`.

## AWS and GitHub setup

### 1. Enable Bedrock and verify Ergo

Enable Amazon Ergo 1.0 model access in the account and verify the US inference
profile in `us-east-1`. The profile routes to us-east-1, us-east-2, us-west-1
and us-west-2. A low-cost smoke test with administrative credentials is:

```sh
aws bedrock-runtime converse \
  --region us-east-1 \
  --model-id us.amazon.ergo-1.0 \
  --messages '[{"role":"user","content":[{"text":"Reply with one word: ok"}]}]' \
  --inference-config '{"maxTokens":128}' \
  --query 'stopReason' --output text
```

This command is only a setup check. CI does not need AWS CLI credentials or a
pre-installed AWS CLI.

### 2. Add the GitHub OIDC identity provider

In IAM, add the OpenID Connect provider
`https://token.actions.githubusercontent.com` with audience
`sts.amazonaws.com`, if it does not already exist. Follow the AWS console/CLI
flow for GitHub Actions; do not create long-lived IAM user keys for this
reviewer.

### 3. Create the least-privilege role

Replace `ACCOUNT_ID` below. This trust policy accepts only this repository's
pull-request tokens, and only when the job is the workflow pinned on `main`.
The exact `job_workflow_ref` is what prevents a modified PR workflow from
using the role.

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Principal": {
        "Federated": "arn:aws:iam::ACCOUNT_ID:oidc-provider/token.actions.githubusercontent.com"
      },
      "Action": "sts:AssumeRoleWithWebIdentity",
      "Condition": {
        "StringEquals": {
          "token.actions.githubusercontent.com:aud": "sts.amazonaws.com",
          "token.actions.githubusercontent.com:sub": "repo:ab2525/kubetorio:pull_request",
          "token.actions.githubusercontent.com:event_name": "pull_request_target"
        },
        "StringLike": {
          "token.actions.githubusercontent.com:job_workflow_ref": "ab2525/kubetorio/.github/workflows/advisory-review.yml@refs/heads/main"
        }
      }
    }
  ]
}
```

If the workflow path, repository or default branch changes, update this
condition. Keep the role's maximum session duration at one hour.

Attach this permissions policy. The first resource is the source inference
profile; the four foundation-model resources are the US profile's destinations.
There are no S3, EC2, IAM, logging or other Bedrock permissions.

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "InvokeOnlyErgoUS",
      "Effect": "Allow",
      "Action": [
        "bedrock:InvokeModel",
        "bedrock:InvokeModelWithResponseStream"
      ],
      "Resource": [
        "arn:aws:bedrock:us-east-1:ACCOUNT_ID:inference-profile/us.amazon.ergo-1.0",
        "arn:aws:bedrock:us-east-1::foundation-model/amazon.ergo-1.0",
        "arn:aws:bedrock:us-east-2::foundation-model/amazon.ergo-1.0",
        "arn:aws:bedrock:us-west-1::foundation-model/amazon.ergo-1.0",
        "arn:aws:bedrock:us-west-2::foundation-model/amazon.ergo-1.0"
      ]
    }
  ]
}
```

### 4. Configure repository variables

Under Settings > Secrets and variables > Actions > Variables, add:

- `KUBETORIO_BEDROCK_REVIEW_ROLE_ARN` (required): the role ARN, for example
  `arn:aws:iam::ACCOUNT_ID:role/kubetorio-advisory-review`.
- `KUBETORIO_BEDROCK_REVIEW_REGION` (optional): defaults to `us-east-1`. If
  changed, update the inference-profile resource and regional destinations in
  the role policy.

No AWS access key or secret belongs in repository secrets. If the role
variable is empty, the workflow skips the model call and posts a clear setup
notice instead of failing CI.

### 5. Allow `pull_request_target` for this workflow

GitHub blocks `pull_request_target` in public repositories
[by default](https://docs.github.com/en/actions/reference/security/securely-using-pull_request_target#default-policy-for-pull_request_target).
Until a repository administrator adds an Actions policy that allows it, every
run ends in `startup_failure` with no jobs and no log. In Settings > Actions >
Policies, create an active policy that targets only
`.github/workflows/advisory-review.yml` and allows only the
`pull_request_target` event, or run:

```sh
gh api -X POST repos/ab2525/kubetorio/actions/policies --input - <<'JSON'
{
  "name": "Allow pull_request_target for the advisory review",
  "enforcement": "active",
  "conditions": {
    "workflow_path": {
      "include": [".github/workflows/advisory-review.yml"],
      "exclude": []
    }
  },
  "rules": [
    {
      "type": "restrict_action_events",
      "parameters": { "allowed_events": ["pull_request_target"] }
    }
  ]
}
JSON
```

Keep the policy scoped to this one file, so the default block still covers any
other workflow. To check it, close and reopen a pull request: the "Advisory
review" run should have a `review` and a `publish` job.

The workflow starts reviewing PRs after it has landed on the base branch.
`pull_request_target` reads the workflow from the base branch, so the PR that
first introduces it cannot review itself.

## Cost and latency

Ergo US on-demand rates used by the Pi 1.10.0 catalog in us-east-1 are:

| Usage | USD |
| --- | ---: |
| Input | $1.10 / 1M tokens |
| Output | $3.30 / 1M tokens |
| Cache read | $0.033 / 1M tokens |
| Cache write | $1.375 / 1M tokens |

Check [Amazon Bedrock pricing](https://aws.amazon.com/bedrock/pricing/) for
current rates. The workflow limits output to 8,192 tokens, the diff to 256 KiB
per chunk and at most four chunks (1 MiB total), Pi's stdout to 8 MiB per
chunk, the review comment to 20,000 characters, and all chunks together to 10
minutes. Later chunks beyond the hard limit are named but not reviewed. It
does not set a hard AWS spend cap; use an AWS Budgets alert for the account or
role if needed.

Measured on 2026-12-20 with Pi 1.10.0 and Ergo (details in
[advisory-review-verification.md](advisory-review-verification.md)):

- Seeded-defect fixture: 25.7 s, 33,102 total tokens, about $0.0235.
- Clean fixture: 13.3 s, 17,039 total tokens, about $0.0116.

Expect a small PR to take roughly 15-30 seconds of model time, plus GitHub
queue, checkout and npm install time. Larger PRs and more caller/test reading
cost more. Uncached input adds $0.11 per 100k tokens at the rate above. The
timeout is a hard stop, but a long run can still consume more than the fixture
estimates.

## Verification and local tests

The helper tests need only Node:

```sh
cd .github/advisory-reviewer
npm ci --ignore-scripts
npm test
```

The fixture verifier calls Pi with Bedrock and therefore needs local Pi/Bedrock
authentication. It uses the same pinned prompt, model, tools and parser as CI.
Run it after changing the prompt, model, output validation or fixtures:

```sh
node test/advisory-review/run-fixture.mjs seeded-defect
node test/advisory-review/run-fixture.mjs clean
```

Set `PI_CLI=/path/to/pi/dist/cli.js` to use the pinned runtime, or let the
script use `.github/advisory-reviewer/node_modules` after `npm ci`; otherwise
it uses `pi` on `PATH`. It copies authentication from `PI_CODING_AGENT_DIR` or
`~/.pi/agent`. `KEEP_FIXTURE_TEMP=1` keeps the temporary head, diff, JSON and
review for inspection. The script asserts that:

- the seeded diff gets a `Must fix` finding for `PageCount` with a
  `paginate/paginate.go:Lx-Ly` reference;
- the clean diff gets `Looks good. Ship.` and no severity heading.

The fixtures are in `test/advisory-review/fixtures/`.

## Troubleshooting

- **`startup_failure`, no jobs, no log:** open the run's page on GitHub; the
  reason is under Annotations and is not in the API. "GitHub restricts
  `pull_request_target` on public repositories by default" means the policy in
  setup step 5 is missing. The `advisory-review-health` job in `ci.yml` puts a
  warning on the PR when its advisory run ended this way or never appeared.
- **Setup comment on every PR:** the role variable is empty. Add
  `KUBETORIO_BEDROCK_REVIEW_ROLE_ARN`; no AWS keys are needed.
- **AWS credentials notice:** check the role trust conditions, the OIDC
  provider, the role ARN, and that the workflow path/ref still matches
  `job_workflow_ref`. Also verify model access in us-east-1.
- **Authentication notice:** Pi reported auth evidence (for example an
  `AccessDeniedException`, HTTP 401/403, or expired token). Check the role and
  model access. Timeout, malformed-output, context-limit and model/service
  notices do not claim an auth failure.
- **Timeout notice:** the review did not finish within its deadline. The diff
  is split into chunks first; reduce the change size or raise
  `LOCAL_REVIEW_TIMEOUT_MS` for local runs. CI keeps one 10-minute budget for
  all chunks.
- **Model error:** check Bedrock service health/quota and that
  `us.amazon.ergo-1.0` is still available. The existing CI jobs are unaffected.
- **Malformed/output-limit notice:** inspect the run's artifacts and logs. Raw
  model output is not posted as a finding. Re-run the fixture verifier before
  changing validation. `KEEP_REVIEW_TEMP=1 make review` keeps local Pi output.
- **Context-limit / oversized review:** split the PR. `make review` already
  chunks up to the hard limit and names anything left out; it never reports an
  oversized review as a credentials failure.
- **Credential guard notice:** treat it as a security event. Check that the
  broker/UID isolation and output validation were not changed before posting
  another review.
- **Comment not updated:** the publisher looks for its marker on comments by
  `github-actions[bot]` only. It does not overwrite user comments.
