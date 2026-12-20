# Advisory reviewer verification

Date: 2026-12-20
Ticket: KUB-139
Model: Amazon Bedrock `us.amazon.ergo-1.0`
Pi: 1.10.0
Ponytail review prompt: 5.4.0, commit
`4b36f09c2754e7663f93afe1ee8b79b684e59356`

The checks below ran through `test/advisory-review/run-fixture.mjs`, using the
same Ergo model, Pi flags, tool allowlist, vendored Ponytail rubric, output
contract, parser, sanitizer, and cost calculation as the CI path. The only
difference is that the local verifier uses the developer's Pi authentication
instead of the GitHub OIDC credential broker.

## Seeded-defect diff

Fixture: `test/advisory-review/fixtures/seeded-defect`

The change rewrites a correct ceiling-division formula:

```go
return (total + size - 1) / size
```

to:

```go
if total == 0 {
    return 0
}
return (total + size) / size
```

Result: passed the verifier's assertion. Ergo produced a concrete `Must fix`
finding at `paginate/paginate.go:L5-L9`, with exact input/output cases and a
smallest fix. It also found the test gap. Measured run: 25.7 seconds, 33,102
total tokens, estimated model cost $0.0235.

Full review:

> What this change does: It rewrites `PageCount` in `paginate/paginate.go`, adding a special case for `total == 0` and changing the page formula. Per the README, this is a tiny in-process library with one caller per process, so load is not a concern; only correctness matters.
>
> ### Must fix
>
> 1. **Exact multiples get one page too many** (`paginate/paginate.go:L5-L9`)
>    - **What this is:** `PageCount` computes how many pages are needed, so the result must be a ceiling division: `PageCount(total, size)` should be the smallest `n` with `n*size >= total`.
>    - **Problem:** `(total + size) / size` adds an extra page whenever `total` divides evenly by `size`. Concrete cases: `PageCount(9, 3)` returns `4` instead of `3`; `PageCount(3, 3)` returns `2` instead of `1`; `PageCount(100, 10)` returns `11` instead of `10`. The old formula `(total + size - 1) / size` handled all of these correctly, including `total == 0`, so the rewrite fixes nothing and breaks exact multiples.
>    - **Fix:** Delete the special case and restore the one-line formula: `return (total + size - 1) / size`. This is smaller than the new code and correct at both boundaries.
>    - **If we skip it:** Any caller paging an exact multiple shows an extra empty page (for example, 9 items at size 3 produce 4 pages), and loops that trust the count may index past the last real page.
>
> ### Should fix
>
> 2. **The only test misses the broken boundary** (`paginate/paginate_test.go:L5-L8`)
>    - **What this is:** The test checks only `PageCount(10, 3) == 4`, which is not an exact multiple.
>    - **Problem:** The wrong formula passes this case, so the bug in finding 1 ships undetected. A regression test for `PageCount(9, 3) == 3` and `PageCount(3, 3) == 1` fails on the new code and passes on the fixed code.
>    - **Fix:** Add table cases for an exact multiple, a non-multiple, and zero: `(9,3)=3`, `(10,3)=4`, `(0,3)=0`. No new test infrastructure needed.
>    - **If we skip it:** The same off-by-one can be reintroduced later without any test failing.
>
> Verdict: fix 1 and 2 first.

## Clean diff

Fixture: `test/advisory-review/fixtures/clean`

The change replaces one test with a table test covering a partial page, an
exact multiple, size one, and an empty total. Production code is unchanged.

Result: passed the verifier's assertion. Ergo produced an explicit
no-findings result. Measured run: 13.3 seconds, 17,039 total tokens, estimated
model cost $0.0116.

Full review:

> What this change does: It replaces the single PageCount check with a table of four cases: a partial page, an exact multiple, size one, and an empty list. No production code changes; this is a test-only PR, judged against the README's stated load of one caller per process with a positive page size.
>
> Looks good. Ship. Checked the full diff, paginate/paginate.go, the new paginate/paginate_test.go, the base versions of both files, README, and go.mod. All four expected values match `(total+size-1)/size`, the empty case correctly yields 0, and the `t.Run` closure is safe on Go 1.21 because the subtests run synchronously (no `t.Parallel`). Zero or negative page sizes are not tested, which is fine because the README and doc comment make a positive size a caller precondition.

## Sandbox integration run

After the two fixture runs, I also exercised the production `run-review.mjs`
path inside an Ubuntu 24.04 container with Node 24 and sudo. The script created
the two unprivileged users, started the credential broker, handed Pi only the
loopback broker URI, and reviewed the seeded-defect fixture through Bedrock.
It produced `review/ok` with a concrete finding in 18.1 seconds for 25,271
total tokens (estimated model cost $0.0176). This run caught and fixed an
expiration-format mismatch: the broker now normalizes AWS's timestamp to the
UTC form the AWS SDK's container-credential parser requires.

## Helper tests

`cd .github/advisory-reviewer && npm test` passes 20 tests. They cover the
Ponytail prompt hash, Pi manifest/lockfile pins, Pi JSON parsing, model errors,
no-findings/findings validation, missing file/line references, oversized
output, credential-leak rejection, @mention neutralization, infrastructure
notices, setup notices, Ergo cost calculation, and comment
create/update/de-duplication through a mocked GitHub API.

## Re-run

```sh
cd .github/advisory-reviewer && npm ci --ignore-scripts && npm test
PI_CLI=/path/to/pinned/pi/dist/cli.js \
  node ../../test/advisory-review/run-fixture.mjs seeded-defect
PI_CLI=/path/to/pinned/pi/dist/cli.js \
  node ../../test/advisory-review/run-fixture.mjs clean
```

Model output is not deterministic. The assertions are the acceptance check;
the exact wording and token counts in this report are the recorded run, not a
fixed snapshot.
