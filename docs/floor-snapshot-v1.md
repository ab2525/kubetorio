# Floor snapshot, version 1

Written by Claude (AI), 2026-12-23. The contract between the Tomradery plugin, which writes it, and any window that draws the floor, such as Kubetorio. Both sides build against this page, so neither waits for the other. Change it here first, then in code.

## Rules

- One JSON file, UTF-8, replaced whole: write a temporary file beside it, then rename. A reader never sees half a file.
- It is a projection. Losing it loses nothing.
- **It carries keys, counts, states and times only.** No ticket titles, no bodies, no people's names, no customer data. Factorio sends its whole world to every connected player and keeps it in the save.
- Times are ISO 8601 in UTC.
- A reader refuses a `v` it does not know, and ignores fields it does not know.
- Arrays are sorted by `id` or `key`, `stations` included, so equal floors give equal files apart from `at`.
- A snapshot older than 60 seconds is stale. Windows say so and keep the last picture. The writer rewrites the file at least every 20 seconds.

## Shape

```json
{
  "v": 1,
  "project": "RAD",
  "at": "2026-12-23T06:30:00Z",
  "stations": [
    { "id": "build", "label": "Build", "count": 3, "blocked": 1, "oldestSince": "2026-12-23T05:10:00Z" },
    { "id": "desk", "label": "Decision desk", "count": 2, "blocked": 0, "oldestSince": "2026-12-23T04:00:00Z" },
    { "id": "intake", "label": "Intake", "count": 0, "blocked": 0, "oldestSince": null },
    { "id": "ready", "label": "Ready", "count": 0, "blocked": 0, "oldestSince": null },
    { "id": "review", "label": "Review", "count": 0, "blocked": 0, "oldestSince": null },
    { "id": "ship", "label": "Ship", "count": 0, "blocked": 0, "oldestSince": null }
  ],
  "items": [
    { "key": "RAD-12", "station": "build", "since": "2026-12-23T05:10:00Z", "blocked": false, "needsPerson": false, "worker": "s-1" }
  ],
  "workers": [
    { "id": "s-1", "station": "build", "engine": "claude-code", "state": "working", "item": "RAD-12", "since": "2026-12-23T05:12:00Z" }
  ],
  "flows": [
    { "from": "ready", "to": "build", "moved24h": 7 }
  ],
  "desk": { "waiting": 2, "oldestSince": "2026-12-23T04:00:00Z", "decidedToday": 3, "budget": 8 }
}
```

## Stations

All six are always present, even when empty, and a reader refuses a snapshot that leaves one out. The table gives their order on the floor; in the file they are sorted by `id`, so a window looks a station up by `id` and never by position.

| id | Label | Holds |
|---|---|---|
| `intake` | Intake | status Backlog |
| `ready` | Ready | status To Do |
| `build` | Build | status Doing |
| `review` | Review | status Verifying |
| `ship` | Ship | status Done in the last 24 hours |
| `desk` | Decision desk | nothing of its own: see below |

Cancelled tickets and epics are never on the floor. A ticket waiting on a person stays at its own station with `needsPerson: true`; the `desk` object counts them. The `desk` station's `count` equals `desk.waiting`.

## Fields

- `since`: when the item reached its station. When the writer cannot know, the item's last update.
- `blocked`: it waits on an open ticket.
- `worker`: the id of the worker on it, or null.
- `workers[].state`: `working`, `waiting` (for a person or a limit), `stuck` (no sign of life for 15 minutes) or `gone` (ended in the last 5 minutes). `id` is opaque and carries no name or path.
- `workers[].item`: the key of the ticket it is on, or null when it has no ticket on the floor.
- `workers` is empty until session signals exist. Windows must draw that floor too.
- `flows[].moved24h`: moves between two stations in the last 24 hours. Pairs with none are left out.
- `desk` is null until the decision desk exists.
- `oldestSince` is null when nothing is there.
