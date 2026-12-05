# Decision notes

Short ADR-style copies of the cross-cutting choices for this repository. The
authoritative notes also live in the project's Tomrade decision log; these copies
keep them beside the code.

| # | Decision | Areas |
|---|----------|-------|
| 0001 | [Stack: Go bridge + Lua Factorio mod on pinned Factorio 2.0.x headless](0001-stack-go-bridge-lua-factorio-mod.md) (version pin superseded by 0008) | language, framework, build, testing, repository layout, transport |
| 0002 | [Owner answers to spec §14 open questions](0002-owner-answers-to-spec-14-open-questions.md) | naming, rollout, join access, pod logs, git provider, terraform, distribution |
| 0003 | [Package management: Go modules and Make](0003-package-management-go-modules-and-make.md) | package manager, build |
| 0004 | [Formatting and lint: gofmt and go vet](0004-formatting-and-lint-gofmt-and-go-vet.md) | lint, formatting |
| 0005 | [CI: GitHub Actions running build, test and lint](0005-ci-github-actions-build-test-lint.md) | CI, testing |
| 0006 | [State and routing: no frontend state library or router](0006-state-and-routing-no-frontend.md) | state, routing |
| 0007 | [Deployment shape: compose + kind for dev, one Helm pod for deployment](0007-deployment-shape-compose-kind-helm.md) | deployment |
| 0008 | [Factorio 2.1.x headless pin (supersedes 0001's version pin)](0008-factorio-2-1-headless-pin.md) | framework, build, testing, deployment |
