# kubetorio

A factorio mod and bridge layer for managing your kubernetes clusters. You already spend all night in Factorio, why not all day too?

The bridge is Go, the mod is Lua, and the two talk over RCON through a stock
Factorio 2.1.x headless server. See [CLAUDE.md](CLAUDE.md) for the stack, the
build/test/lint commands, the repository layout and the Tomrade conventions.
Cross-cutting choices are recorded in [docs/decisions/](docs/decisions/).
The advisory Ergo/Ponytail pull-request review, its AWS OIDC setup and its
cost/limits are documented in [docs/ADVISORY_REVIEW.md](docs/ADVISORY_REVIEW.md).
