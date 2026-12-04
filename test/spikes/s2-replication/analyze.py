#!/usr/bin/env python3
"""Compare S2 server/client per-tick snapshots. Throwaway spike code."""
import json
import sys


def load(path):
    rows = []
    with open(path, encoding="utf-8") as handle:
        for line in handle:
            line = line.strip()
            if not line:
                continue
            try:
                rows.append(json.loads(line))
            except json.JSONDecodeError:
                continue
    return rows


def entity_key(entities):
    return json.dumps(
        sorted(
            (
                e.get("unit"),
                e.get("name"),
                round(e.get("x", 0), 3),
                round(e.get("y", 0), 3),
                e.get("health"),
                e.get("direction"),
            )
            for e in entities
        ),
        sort_keys=True,
    )


def main():
    server_path, client_path = sys.argv[1], sys.argv[2]
    expected = int(sys.argv[3]) if len(sys.argv) > 3 else 12

    server_rows = load(server_path)
    client_rows = load(client_path)
    if not server_rows:
        raise SystemExit("no server snapshots")
    if not client_rows:
        raise SystemExit("no client snapshots")

    server = {row["tick"]: row for row in server_rows}
    client = {row["tick"]: row for row in client_rows}
    common = sorted(set(server) & set(client))

    server_last = server_rows[-1]
    client_last = client_rows[-1]

    # Tick-aligned comparison: does the client state at tick T match the
    # server state at tick T? Also try small lags to see whether RCON changes
    # arrive as tick-stamped input actions (lag 0) or as state updates that
    # land a few ticks later on the client.
    mismatches = {}
    for lag in range(0, 11):
        bad = 0
        compared = 0
        for tick in common:
            if tick - lag not in server:
                continue
            compared += 1
            if entity_key(client[tick]["entities"]) != entity_key(server[tick - lag]["entities"]):
                bad += 1
        mismatches[lag] = {"compared": compared, "mismatched": bad}
    best_lag = min(mismatches, key=lambda lag: mismatches[lag]["mismatched"])

    stable_ticks = [t for t in common if t >= max(common) - 120]
    stable_bad = sum(
        1
        for tick in stable_ticks
        if entity_key(client[tick]["entities"]) != entity_key(server[tick]["entities"])
    )

    last_common = common[-1]
    server_at_common = server[last_common]
    client_at_common = client[last_common]
    server_marker = server_at_common.get("storage_marker")
    client_marker = client_at_common.get("storage_marker")
    server_counter = server_at_common.get("storage_counter") or 0
    client_counter = client_at_common.get("storage_counter") or 0
    server_commands = server_at_common.get("commands_seen") or 0
    client_commands = client_at_common.get("commands_seen") or 0
    storage_replicated = (
        server_marker is not None
        and server_marker == client_marker
        and server_counter == client_counter
    )
    commands_replicated = server_commands > 0 and server_commands == client_commands
    client_screenshot = any(r.get("screenshot") for r in client_rows)

    final_match = entity_key(server_last["entities"]) == entity_key(client_last["entities"])
    expected_ok = (
        len(server_last["entities"]) == expected
        and len(client_last["entities"]) == expected
    )

    summary = {
        "server_snapshots": len(server_rows),
        "client_snapshots": len(client_rows),
        "server_tick_range": [server_rows[0]["tick"], server_last["tick"]],
        "client_tick_range": [client_rows[0]["tick"], client_last["tick"]],
        "common_ticks": len(common),
        "final_server_entities": len(server_last["entities"]),
        "final_client_entities": len(client_last["entities"]),
        "expected_entities": expected,
        "final_match": final_match,
        "stable_window_ticks": len(stable_ticks),
        "stable_window_mismatches": stable_bad,
        "tick_aligned_mismatches": mismatches[0],
        "best_lag": best_lag,
        "lag_table": mismatches,
        "server_storage_marker": server_marker,
        "client_storage_marker": client_marker,
        "server_storage_counter": server_counter,
        "client_storage_counter": client_counter,
        "server_commands_seen": server_commands,
        "client_commands_seen": client_commands,
        "storage_replicated": storage_replicated,
        "commands_replicated": commands_replicated,
        "server_rcon_print_ok": server_at_common.get("rcon_print_ok"),
        "client_rcon_print_ok": client_at_common.get("rcon_print_ok"),
        "client_screenshot": client_screenshot,
    }
    print(json.dumps(summary, indent=2, sort_keys=True))

    ok = True
    if not final_match:
        print("FAIL: final server/client entity sets differ")
        ok = False
    if not expected_ok:
        print("FAIL: final entity count is not the expected one on both peers")
        ok = False
    if not storage_replicated:
        print("FAIL: RCON storage writes did not appear in client storage")
        ok = False
    if not commands_replicated:
        print("FAIL: RCON command counter did not advance on both peers")
        ok = False
    if stable_bad:
        print("FAIL: stable-window tick-aligned snapshots differ")
        ok = False
    if not client_screenshot:
        print("WARN: client did not take its own screenshot")
    if ok:
        print("S2_ANALYZE PASS")
    sys.exit(0 if ok else 1)


if __name__ == "__main__":
    main()
