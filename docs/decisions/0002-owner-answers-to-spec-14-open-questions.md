---
title: "Owner answers to spec §14 open questions"
status: accepted
date: 2026-12-02
areas: [naming, language, rollout, join access, pod logs, git provider, terraform, node join, distribution, packaging]
---

# Owner answers to spec §14 open questions

## Context

kubetorio-spec.md §14 lists seven questions for the owner. Some must be settled before particular milestones: Q2 before M0, Q7 before M6, Q5 before M12 and Q6 before M13. The owner answered them on 2026-12-01 (KUB-21).

## Decision

1. **Name:** `kubetorio` is final. It is used as the mod portal name, Go module path, Helm chart and repo name, and the `/kt-*` command prefix stays.
2. **Bridge language:** Go is confirmed, and decision 0001 stands.
3. **Clusters:** after kind, the first real cluster is `linode-staging`, then `staging-njwe` and `staging-txdl`. Each one goes through observe → dryrun → operate (sandbox namespace) as in §9. **Join access:** at first nobody except the owner.
4. **Pod logs:** they may be viewable. They are controlled by a global switch AND by the per-context setting from §9, and logs show only when both are on. Both default to off. Docs and the toggle text must warn that every connected client sees the log lines and that they are stored in saves.
5. **Git provider for V3/M12:** GitHub (github.com) is the first implementation behind the interface, with the API base URL kept configurable.
6. **Terraform for V4/M13:**
   - Providers: aws, docker, openstack, incus.
   - Node-join path: Terraform creates the instance, then the owner's existing playbooks join it to the cluster once it is reachable over SSH. The bridge's progress states (instance created → joined → Ready) have to allow for this playbook step.
   - Runner: the owner's current pipeline, stated as "pr to local for now".
   - Pool sizing (keyed per node vs by count): **NOT YET ANSWERED**. It must be decided before M15 scale-down. Until then, follow M15: scale-down only for pools keyed per node, and refuse it for count-sized pools.
7. **Distribution:** public listing on the Factorio mod portal. Check the brand guidelines from §13 (Kubernetes/CNCF and Factorio/Wube) before any logo appears on the portal page.

## Alternatives considered

Rename the project. Use another bridge language. Private distribution only (manual copy, spike S6). A per-context log setting only (spec §9) or a global switch only. GitLab or Gitea as the first Git provider.

## Consequences

- §14 is closed except for Q6 pool sizing.
- §9 changes: pod logs need a global kill switch in addition to the per-context setting.
- M14/M15: the Terraform design must hand off to external join playbooks.
- M6: packaging targets the public mod portal.
- Rollout: nobody but the owner gets join access at first, so the read-visibility risk is limited to the owner until access is extended. Extending it needs a new decision.
